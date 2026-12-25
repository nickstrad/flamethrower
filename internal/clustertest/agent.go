package clustertest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/nickstrad/flamethrower/internal/agent"
	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/httpapi"
)

// DefaultCapacity is what a fake node offers: room for several default-sized jobs.
var DefaultCapacity = agent.Capacity{VCPUs: 4, MemMiB: 4096, DiskMiB: 8192}

// Node is a fake agent: it speaks the agent HTTP API through httpapi.Client (the
// agent.ControlPlane implementation) and moves bytes with httpapi.Transfer (the
// agent.Transfer implementation), as internal/agent does, but runs nothing. Every call
// is an explicit step of the test; there is no background heartbeat.
type Node struct {
	c       *Cluster
	CP      *httpapi.Client
	X       *httpapi.Transfer
	ID      domain.NodeID
	Name    string
	Session domain.SessionID

	mu  sync.Mutex
	seq int64
}

// Attempt is one grant as the fake agent holds it: the session that was granted it
// names its outcome.
type Attempt struct {
	ID      domain.AttemptID
	Job     domain.JobID
	Node    domain.NodeID
	Session domain.SessionID
	Spec    domain.Spec
}

func ctx30() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), 30*time.Second)
}

// NewNode registers a fresh node (amd64, the firecracker capability, DefaultCapacity).
func (c *Cluster) NewNode(name string) *Node {
	c.t.Helper()
	n := &Node{c: c, CP: c.AgentClient(), X: &httpapi.Transfer{HTTP: httpClient()}, ID: domain.NewNodeID(),
		Name: c.ID + "-" + name, Session: domain.NewSessionID()}
	if err := n.register(nil); err != nil {
		c.t.Fatalf("clustertest: register %s: %v", name, err)
	}
	return n
}

// NewNodeNamed registers a fresh node with exactly this name (NewNode prefixes the
// cluster's ID), for tests that look nodes up by name.
func (c *Cluster) NewNodeNamed(name string) *Node {
	c.t.Helper()
	n := &Node{c: c, CP: c.AgentClient(), X: &httpapi.Transfer{HTTP: httpClient()}, ID: domain.NewNodeID(),
		Name: name, Session: domain.NewSessionID()}
	if err := n.register(nil); err != nil {
		c.t.Fatalf("clustertest: register %s: %v", name, err)
	}
	return n
}

func (n *Node) register(supersedes *domain.SessionID) error {
	ctx, cancel := ctx30()
	defer cancel()
	_, err := n.CP.Register(ctx, agent.RegisterReq{NodeID: n.ID, SessionID: n.Session, Name: n.Name,
		Arch: domain.ArchAMD64, Capabilities: []string{domain.CapFirecracker}, FCVersion: "v1.19.0",
		Capacity: DefaultCapacity, Supersedes: supersedes})
	return err
}

// Takeover registers a new session for this node that supersedes the current one, as a
// restarted agent does (PLAN.md section 2.4): the old session's live attempts go through
// the loss path (LOST, outcome checked, charged) before the answer. It returns the old
// session.
func (n *Node) Takeover() domain.SessionID {
	n.c.t.Helper()
	old := n.Session
	n.mu.Lock()
	n.Session, n.seq = domain.NewSessionID(), 0
	n.mu.Unlock()
	if err := n.register(&old); err != nil {
		n.c.t.Fatalf("clustertest: takeover of %s: %v", n.Name, err)
	}
	return old
}

// Claim sends one claim with a new claim ID and returns the grants.
func (n *Node) Claim() []Attempt {
	n.c.t.Helper()
	ctx, cancel := ctx30()
	defer cancel()
	gs, err := n.CP.Claim(ctx, n.Session, domain.NewClaimID(), DefaultCapacity)
	if err != nil {
		n.c.t.Fatalf("clustertest: claim on %s: %v", n.Name, err)
	}
	out := make([]Attempt, 0, len(gs))
	for _, g := range gs {
		out = append(out, Attempt{ID: g.AttemptID, Job: g.Spec.JobID, Node: n.ID, Session: n.Session, Spec: g.Spec})
	}
	return out
}

// ClaimOne claims and requires exactly one grant.
func (n *Node) ClaimOne() Attempt {
	n.c.t.Helper()
	as := n.Claim()
	if len(as) != 1 {
		n.c.t.Fatalf("clustertest: %s was granted %d attempts, want 1", n.Name, len(as))
	}
	return as[0]
}

// Beat is one heartbeat's lists.
type Beat struct {
	Holding []domain.AttemptID
	Started []domain.AttemptID
	Stopped []agent.StoppedAttempt
}

// Heartbeat sends one heartbeat with the next seq and returns the reply.
func (n *Node) Heartbeat(b Beat) (agent.HeartbeatResp, error) {
	n.mu.Lock()
	n.seq++
	req := agent.HeartbeatReq{SessionID: n.Session, Seq: n.seq, Holding: b.Holding, Started: b.Started,
		Stopped: b.Stopped, Free: DefaultCapacity}
	n.mu.Unlock()
	ctx, cancel := ctx30()
	defer cancel()
	return n.CP.Heartbeat(ctx, req)
}

// MustHeartbeat is Heartbeat that fails the test on an error or an unaccepted beat.
func (n *Node) MustHeartbeat(b Beat) agent.HeartbeatResp {
	n.c.t.Helper()
	r, err := n.Heartbeat(b)
	if err != nil {
		n.c.t.Fatalf("clustertest: heartbeat from %s: %v", n.Name, err)
	}
	if !r.Accepted {
		n.c.t.Fatalf("clustertest: heartbeat from %s not accepted", n.Name)
	}
	return r
}

// SuccessOutcome is the outcome.json internal/agent writes after a successful run whose
// output.tar is payload.
func SuccessOutcome(a Attempt, payload []byte) domain.Outcome {
	start := time.Now().UTC().Truncate(time.Millisecond)
	d := domain.DigestOf(payload)
	code := int32(0)
	return domain.Outcome{Version: 1, JobID: a.Job, AttemptID: a.ID, NodeID: a.Node, SessionID: a.Session,
		State: domain.AttemptSucceeded, Reason: domain.ReasonOK, ExitCode: &code, CommandStarted: true,
		StartedAt: start, EndedAt: start.Add(time.Millisecond), OutputDigest: &d, OutputLen: int64(len(payload)),
		Entries: 1}
}

// UploadSuccess writes output.tar (payload) and then outcome.json, through signed URLs
// asked for by the attempt's own session, in the order internal/agent uses. After it
// returns, the attempt's success is durable and only Complete (or the loss path) can
// take it into account.
func (n *Node) UploadSuccess(a Attempt, payload []byte) domain.Outcome {
	n.c.t.Helper()
	ctx, cancel := ctx30()
	defer cancel()
	urls, err := n.CP.Uploads(ctx, a.Session, a.ID, []string{"output.tar", "outcome.json"})
	if err != nil {
		n.c.t.Fatalf("clustertest: uploads for %s: %v", a.ID, err)
	}
	o := SuccessOutcome(a, payload)
	body := domain.Encode(o)
	for _, f := range []struct {
		name string
		b    []byte
	}{{"output.tar", payload}, {"outcome.json", body}} {
		if err := n.X.Put(ctx, urls[f.name], bytes.NewReader(f.b), int64(len(f.b))); err != nil {
			n.c.t.Fatalf("clustertest: put %s of %s: %v", f.name, a.ID, err)
		}
	}
	return o
}

// FailureOutcome is the outcome.json internal/agent writes for an attempt that failed
// with reason after its command started; exit is the command's exit code (nil if it has
// none). With payload, the attempt also committed an output.tar (a failed command's
// out/ is still collected).
func FailureOutcome(a Attempt, reason string, exit *int32, payload []byte, logSegments int) domain.Outcome {
	start := time.Now().UTC().Truncate(time.Millisecond)
	o := domain.Outcome{Version: 1, JobID: a.Job, AttemptID: a.ID, NodeID: a.Node, SessionID: a.Session,
		State: domain.AttemptFailed, Reason: reason, ExitCode: exit, CommandStarted: true,
		StartedAt: start, EndedAt: start.Add(time.Millisecond), LogSegments: logSegments}
	if payload != nil {
		d := domain.DigestOf(payload)
		o.OutputDigest, o.OutputLen, o.Entries = &d, int64(len(payload)), 1
	}
	return o
}

// UploadOutcome writes output.tar (if payload is not nil), the console log segments
// (log/000001.log, ...) and then outcome.json, through signed URLs asked for by the
// attempt's own session, in the order internal/agent uses.
func (n *Node) UploadOutcome(a Attempt, o domain.Outcome, payload []byte, logs ...[]byte) {
	n.c.t.Helper()
	ctx, cancel := ctx30()
	defer cancel()
	type file struct {
		name string
		b    []byte
	}
	var files []file
	if payload != nil {
		files = append(files, file{"output.tar", payload})
	}
	for i, l := range logs {
		files = append(files, file{fmt.Sprintf("log/%06d.log", i+1), l})
	}
	files = append(files, file{"outcome.json", domain.Encode(o)})
	var names []string
	for _, f := range files {
		names = append(names, f.name)
	}
	urls, err := n.CP.Uploads(ctx, a.Session, a.ID, names)
	if err != nil {
		n.c.t.Fatalf("clustertest: uploads for %s: %v", a.ID, err)
	}
	for _, f := range files {
		if err := n.X.Put(ctx, urls[f.name], bytes.NewReader(f.b), int64(len(f.b))); err != nil {
			n.c.t.Fatalf("clustertest: put %s of %s: %v", f.name, a.ID, err)
		}
	}
}

// Deregister ends the node's session (a draining agent's last call): DRAINING → LEFT.
func (n *Node) Deregister() {
	n.c.t.Helper()
	ctx, cancel := ctx30()
	defer cancel()
	if err := n.CP.Deregister(ctx, n.Session); err != nil {
		n.c.t.Fatalf("clustertest: deregister %s: %v", n.Name, err)
	}
}

// Complete sends Complete once.
func (n *Node) Complete(a Attempt) (agent.CompleteResp, error) {
	ctx, cancel := ctx30()
	defer cancel()
	return n.CP.Complete(ctx, a.Session, a.ID)
}

// CompleteAnswer is the result of resending Complete until a definite answer.
type CompleteAnswer struct {
	Resp  agent.CompleteResp
	Err   error // a definite refusal (validation or conflict), or the last error at the deadline
	Tries int   // calls sent, including the answered one
	// Failed counts calls that ended in an infrastructure error (no definite answer).
	Failed int
}

// CompleteUntilAnswered resends Complete, as internal/agent does, until flamed answers
// definitely (success, or a validation/conflict refusal) or d passes. Between tries it
// waits a short, growing interval; that is the agent's backoff, not synchronisation.
func (n *Node) CompleteUntilAnswered(a Attempt, d time.Duration) CompleteAnswer {
	deadline := time.Now().Add(d)
	var ans CompleteAnswer
	wait := 20 * time.Millisecond
	for {
		ans.Tries++
		r, err := n.Complete(a)
		if err == nil {
			ans.Resp, ans.Err = r, nil
			return ans
		}
		ans.Err = err
		if errors.Is(err, domain.ErrValidation) || errors.Is(err, domain.ErrConflict) {
			return ans
		}
		ans.Failed++
		if time.Now().After(deadline) {
			ans.Err = fmt.Errorf("no definite answer after %d tries in %s: %w", ans.Tries, d, err)
			return ans
		}
		time.Sleep(wait)
		if wait < 200*time.Millisecond {
			wait *= 2
		}
	}
}

// Release hands an attempt back (drain): ABANDONED, not charged.
func (n *Node) Release(a Attempt) {
	n.c.t.Helper()
	ctx, cancel := ctx30()
	defer cancel()
	if err := n.CP.Release(ctx, a.Session, a.ID); err != nil {
		n.c.t.Fatalf("clustertest: release %s: %v", a.ID, err)
	}
}

// ---- the CLI side through the API ----

// PublishImage uploads a tiny kernel and rootfs blob through signed URLs and tags
// name:tag with them (amd64). Nothing boots them: fake agents never run a VM.
func (c *Cluster) PublishImage(name, tag string) {
	c.t.Helper()
	ctx, cancel := ctx30()
	defer cancel()
	api := c.APIClient()
	kernel, rootfs := []byte("clustertest kernel "+c.ID), []byte("clustertest rootfs "+c.ID)
	kd, rd := domain.DigestOf(kernel), domain.DigestOf(rootfs)
	ups, err := api.BlobUploads(ctx, []string{kd.String(), rd.String()})
	if err != nil {
		c.t.Fatalf("clustertest: blob uploads: %v", err)
	}
	body := map[string][]byte{kd.String(): kernel, rd.String(): rootfs}
	x := &httpapi.Transfer{HTTP: httpClient()}
	for _, u := range ups {
		if u.Put == nil {
			continue
		}
		b := body[u.Digest]
		if err := x.Put(ctx, agent.SignedURL{Method: u.Put.Method, URL: u.Put.URL, Headers: u.Put.Headers},
			bytes.NewReader(b), int64(len(b))); err != nil {
			c.t.Fatalf("clustertest: put blob %s: %v", u.Digest, err)
		}
	}
	if _, err := api.PutTag(ctx, name, tag, httpapi.PutTagRequest{InitContract: 1, Archs: map[string]httpapi.ArchImageDTO{
		domain.ArchAMD64: {Kernel: kd.String(), Rootfs: rd.String(), BootArgs: "console=ttyS0"}}}); err != nil {
		c.t.Fatalf("clustertest: put tag %s:%s: %v", name, tag, err)
	}
}

// Submit sends a job through the API and returns its ID.
func (c *Cluster) Submit(req httpapi.SubmitRequest) domain.JobID {
	c.t.Helper()
	ctx, cancel := ctx30()
	defer cancel()
	id := domain.NewJobID()
	if _, err := c.APIClient().Submit(ctx, id, req); err != nil {
		c.t.Fatalf("clustertest: submit: %v", err)
	}
	return id
}

// Fetch GETs a signed URL and returns the body (status 200 required).
func Fetch(t testing.TB, s *httpapi.SignedDTO) []byte {
	t.Helper()
	if s == nil {
		t.Fatalf("clustertest: no signed URL to fetch")
	}
	ctx, cancel := ctx30()
	defer cancel()
	var buf bytes.Buffer
	x := &httpapi.Transfer{HTTP: httpClient()}
	if _, err := x.Get(ctx, agent.SignedURL{Method: http.MethodGet, URL: s.URL, Headers: s.Headers}, &buf, 64<<20); err != nil {
		t.Fatalf("clustertest: fetch: %v", err)
	}
	return buf.Bytes()
}
