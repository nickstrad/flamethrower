package control

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/nickstrad/flamethrower/internal/domain"
)

// RegisterInput is a register call (PLAN.md section 2.4).
type RegisterInput struct {
	NodeID       domain.NodeID
	SessionID    domain.SessionID
	Name         string
	Arch         string
	Capabilities []string
	FCVersion    string
	Capacity     Capacity
	Supersedes   *domain.SessionID
}

// RegisterAnswer is the reply.
type RegisterAnswer struct {
	Node      NodeRow
	Heartbeat time.Duration
	Lease     time.Duration
	Epoch     domain.EpochID
}

func registerHash(in RegisterInput) string {
	caps := append([]string(nil), in.Capabilities...)
	sort.Strings(caps)
	s := fmt.Sprintf("%s|%s|%s|%s|%s|%s|%d/%d/%d", in.NodeID, in.SessionID, in.Name, in.Arch, strings.Join(caps, ","),
		in.FCVersion, in.Capacity.VCPUs, in.Capacity.MemMiB, in.Capacity.DiskMiB)
	h := sha256.Sum256([]byte(s))
	return hex.EncodeToString(h[:])
}

// Register registers a node session. A superseded session's live attempts go through
// the loss path before the answer.
func (s *Service) Register(ctx context.Context, in RegisterInput) (RegisterAnswer, error) {
	if in.NodeID.IsZero() || in.SessionID.IsZero() {
		return RegisterAnswer{}, errf(domain.ErrValidation, "node_id and session_id are required")
	}
	if in.Arch != domain.ArchAMD64 {
		return RegisterAnswer{}, errf(domain.ErrValidation, "arch %q", in.Arch)
	}
	if in.Name == "" || len(in.Name) > 128 || in.Capacity.VCPUs < 0 || in.Capacity.MemMiB < 0 || in.Capacity.DiskMiB < 0 {
		return RegisterAnswer{}, errf(domain.ErrValidation, "bad name or capacity")
	}
	now := s.clock.Now()
	node, lost, err := s.store.Register(ctx, RegisterReq{
		NodeID: in.NodeID, SessionID: in.SessionID, Name: in.Name, Arch: in.Arch, Capabilities: in.Capabilities,
		FCVersion: in.FCVersion, Capacity: in.Capacity, Supersedes: in.Supersedes, Hash: registerHash(in),
		DrainDeadline: now.Add(s.cfg.DrainGrace),
	}, now)
	if err != nil {
		return RegisterAnswer{}, err
	}
	for _, a := range lost {
		if err := s.settleLost(ctx, a); err != nil {
			s.log.Warn("loss path after takeover", "attempt_id", a.AttemptID.String(), "err", err)
		}
	}
	return RegisterAnswer{Node: node, Heartbeat: s.cfg.Heartbeat, Lease: s.cfg.Limits.Lease, Epoch: s.epoch}, nil
}

// HeartbeatAnswer is the reply to a heartbeat.
type HeartbeatAnswer struct {
	Accepted bool
	Stop     []domain.AttemptID
	Lease    time.Duration
	Draining bool
	// DrainIn is the time left until the node's drain deadline (zero when not
	// draining or already past it). A duration, never a wall-clock time.
	DrainIn time.Duration
}

// Heartbeat renews named leases and reports attempts to stop.
func (s *Service) Heartbeat(ctx context.Context, req HeartbeatReq) (HeartbeatAnswer, error) {
	if len(req.Holding) > 256 || len(req.Started) > 256 || len(req.Stopped) > 256 {
		return HeartbeatAnswer{}, errf(domain.ErrValidation, "too many attempts named")
	}
	res, err := s.store.Heartbeat(ctx, req, s.cfg.Limits, s.clock.Now())
	if err != nil {
		return HeartbeatAnswer{}, err
	}
	for _, a := range res.Lost {
		if err := s.settleLost(ctx, a); err != nil {
			s.log.Warn("loss path after stop", "attempt_id", a.AttemptID.String(), "err", err)
		}
	}
	ans := HeartbeatAnswer{Accepted: res.Accepted, Stop: res.Stop, Lease: s.cfg.Limits.Lease}
	if n, err := s.store.CheckSession(ctx, req.SessionID); err == nil {
		ans.Draining = n.State == NodeDraining
		if ans.Draining && n.DrainDeadline != nil {
			ans.DrainIn = max(n.DrainDeadline.Sub(s.clock.Now()), 0)
		}
	}
	return ans, nil
}

// BlobURL is a signed GET for one blob of a grant.
type BlobURL struct {
	Role   string        `json:"role"` // kernel, rootfs, input
	Name   string        `json:"name,omitempty"`
	Digest domain.Digest `json:"digest"`
	Size   int64         `json:"size"`
	Get    Signed        `json:"get"`
}

// GrantAnswer is one grant as the agent receives it.
type GrantAnswer struct {
	AttemptID domain.AttemptID
	Spec      domain.Spec
	SpecBytes []byte
	Lease     time.Duration
	// Budgets for the agent's local timers (PLAN.md section 2.4).
	StageBudget   time.Duration
	RunBudget     time.Duration
	CollectBudget time.Duration
	Blobs         []BlobURL
	BootArgs      string
}

// Claim grants work to a node session (PLAN.md section 2.4, Claim).
func (s *Service) Claim(ctx context.Context, sid domain.SessionID, cid domain.ClaimID, free Capacity) ([]GrantAnswer, error) {
	node, err := s.store.CheckSession(ctx, sid)
	if err != nil {
		return nil, err
	}
	grants, err := s.store.Claim(ctx, sid, cid, free, s.cfg.Limits, s.cfg.MaxGrants, s.clock.Now())
	if err != nil {
		return nil, err
	}
	out := make([]GrantAnswer, 0, len(grants))
	for _, g := range grants {
		spec, err := domain.DecodeSpec(g.Spec)
		if err != nil {
			return nil, fmt.Errorf("stored spec for %s unreadable: %w", g.Attempt.JobID, err)
		}
		img, ok := spec.Image.Archs[node.Arch]
		if !ok {
			return nil, fmt.Errorf("granted job %s has no %s image", spec.JobID, node.Arch)
		}
		ga := GrantAnswer{AttemptID: g.Attempt.AttemptID, Spec: spec, SpecBytes: g.Spec, Lease: s.cfg.Limits.Lease,
			StageBudget: s.cfg.Limits.StageBudget, RunBudget: time.Duration(spec.TimeoutS) * time.Second,
			CollectBudget: s.cfg.Limits.CollectBudget, BootArgs: img.BootArgs}
		add := func(role, name string, d domain.Digest, size int64) error {
			sg, err := s.obj.PresignGet(ctx, domain.BlobKey(d).String(), s.cfg.SignedTTL)
			if err != nil {
				return err
			}
			ga.Blobs = append(ga.Blobs, BlobURL{Role: role, Name: name, Digest: d, Size: size, Get: sg})
			return nil
		}
		for _, b := range []struct {
			role string
			d    domain.Digest
		}{{"kernel", img.Kernel}, {"rootfs", img.Rootfs}} {
			info, err := s.obj.Head(ctx, domain.BlobKey(b.d).String())
			if err != nil {
				return nil, err
			}
			if err := add(b.role, "", b.d, info.Size); err != nil {
				return nil, err
			}
		}
		for _, in := range spec.Inputs {
			if err := add("input", in.Name, in.Digest, in.Size); err != nil {
				return nil, err
			}
		}
		out = append(out, ga)
	}
	return out, nil
}

// Uploads returns signed create-if-absent PUT URLs for files under one attempt's prefix:
// "outcome.json", "output.tar", or "log/NNNNNN.log", each with a signed HEAD of the same
// key for the check that follows a 412 (PLAN.md section 2.3, D32).
func (s *Service) Uploads(ctx context.Context, sid domain.SessionID, aid domain.AttemptID, names []string) (map[string]Signed, error) {
	if len(names) > 64 {
		return nil, errf(domain.ErrValidation, "too many names")
	}
	a, err := s.store.GetAttempt(ctx, aid)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, coded(domain.ErrConflict, "unknown_attempt", "attempt %s is not known in this epoch", aid)
	}
	if err != nil {
		return nil, err
	}
	if a.SessionID != sid {
		return nil, &FencedError{Reason: FenceSuperseded}
	}
	out := map[string]Signed{}
	for _, n := range names {
		var k domain.Key
		switch {
		case n == "outcome.json":
			k = domain.OutcomeKey(a.JobID, aid)
		case n == "output.tar":
			k = domain.OutputKey(a.JobID, aid)
		default:
			pk, err := domain.ParseKey(domain.AttemptPrefix(a.JobID, aid) + n)
			if err != nil || pk.Kind != domain.KeyLogSegment {
				return nil, errf(domain.ErrValidation, "upload name %q", n)
			}
			k = pk
		}
		sg, err := s.obj.PresignPut(ctx, k.String(), s.cfg.SignedTTL, true)
		if err != nil {
			return nil, err
		}
		head, err := s.obj.PresignHead(ctx, k.String(), s.cfg.SignedTTL)
		if err != nil {
			return nil, err
		}
		sg.Head = &head
		out[n] = sg
	}
	return out, nil
}

// Release hands an attempt back (drain): ABANDONED, not charged (D10), while its lease
// is live. A Release that arrives after the lease expired is not a release (D28): the
// attempt is LOST and goes through the loss path (outcome check, charge) in this call,
// so the reaper's tick never decides between charged and uncharged for one history. The
// answer is the same either way, and a repeat changes nothing.
func (s *Service) Release(ctx context.Context, sid domain.SessionID, aid domain.AttemptID) error {
	job, att, err := s.store.Release(ctx, sid, aid, s.clock.Now())
	if err != nil {
		return err
	}
	if att.State == domain.AttemptLost && !att.Settled && att.SessionID == sid {
		// As on every other path into the loss path, a failure here is the reaper's to
		// finish (UnsettledLost): the attempt is already LOST, which is what Release
		// had to establish.
		if err := s.settleLost(ctx, att); err != nil {
			s.log.Warn("loss path after a release past the lease", "attempt_id", att.AttemptID.String(), "err", err)
		}
		return nil
	}
	if att.State == domain.AttemptAbandoned && !job.State.Terminal() && job.State != domain.JobFinalizing &&
		job.Dispatched >= job.MaxDispatches {
		if _, err := s.Decide(ctx, job.JobID, DecideProposal{Kind: "failure", Reason: domain.ReasonDispatchLimit}); err != nil && !isNotEligible(err) {
			return err
		}
	}
	return nil
}

// Deregister ends a session: DRAINING → LEFT.
func (s *Service) Deregister(ctx context.Context, sid domain.SessionID) error {
	lost, err := s.store.Deregister(ctx, sid, s.clock.Now())
	var fe *FencedError
	if errors.As(err, &fe) {
		return nil // idempotent: an ended session is already gone
	}
	if err != nil {
		return err
	}
	for _, a := range lost {
		if err := s.settleLost(ctx, a); err != nil {
			s.log.Warn("loss path after deregister", "attempt_id", a.AttemptID.String(), "err", err)
		}
	}
	return nil
}

// DrainAnswer says what a drain found and did (D27).
type DrainAnswer struct {
	// Found is the state the node was in when the drain arrived.
	Found NodeState
	// Pending: the node is LOST, and the drain is remembered until it registers again.
	Pending bool
}

// Drain asks a node to leave (D27). ACTIVE: DRAINING now, no new grants. DRAINING or
// LEFT: nothing to do. LOST: the request is recorded and the node starts DRAINING at its
// next Register. An unknown node is not_found (unknown_node).
func (s *Service) Drain(ctx context.Context, nid domain.NodeID) (DrainAnswer, error) {
	now := s.clock.Now()
	found, pending, err := s.store.Drain(ctx, nid, now.Add(s.cfg.DrainGrace), now)
	if errors.Is(err, domain.ErrNotFound) {
		return DrainAnswer{}, coded(domain.ErrNotFound, "unknown_node", "node %s is not known", nid)
	}
	if err != nil {
		return DrainAnswer{}, err
	}
	return DrainAnswer{Found: found, Pending: pending}, nil
}

// Evict ends a node's session (the operator's override for a copied identity). The node
// is LEFT at once; a drain remembered for it (D27) is dropped, since it has left.
func (s *Service) Evict(ctx context.Context, nid domain.NodeID) error {
	lost, err := s.store.Evict(ctx, nid, s.clock.Now())
	if err != nil {
		return err
	}
	for _, a := range lost {
		if err := s.settleLost(ctx, a); err != nil {
			s.log.Warn("loss path after evict", "attempt_id", a.AttemptID.String(), "err", err)
		}
	}
	return nil
}

// ---- views ----

// JobView is a job for the API.
type JobView struct {
	Row        JobRow
	Spec       *domain.Spec
	Result     *domain.Result
	Attempts   []AttemptRow
	WaitReason string
}

// GetJob returns a job with its attempts and, if PENDING with no eligible node, why.
func (s *Service) GetJob(ctx context.Context, id domain.JobID) (JobView, error) {
	row, err := s.store.GetJob(ctx, id)
	if err != nil {
		return JobView{}, err
	}
	v := JobView{Row: row}
	if sp, err := domain.DecodeSpec(row.Spec); err == nil {
		v.Spec = &sp
	}
	if row.State.Terminal() {
		if r, err := domain.DecodeResult(row.Decision); err == nil {
			v.Result = &r
		}
	}
	if v.Attempts, err = s.store.JobAttempts(ctx, id); err != nil {
		return JobView{}, err
	}
	if row.State == domain.JobPending {
		nodes, err := s.store.ListNodes(ctx)
		if err != nil {
			return JobView{}, err
		}
		if !anyEligible(row, nodes) {
			v.WaitReason = domain.ReasonNoEligibleNode
		}
	}
	return v, nil
}

func anyEligible(row JobRow, nodes []NodeRow) bool {
	need := Capacity{VCPUs: row.VCPUs, MemMiB: row.MemMiB, DiskMiB: row.DiskMiB}
	for _, n := range nodes {
		if n.State != NodeActive || !n.Capacity.Fits(need) {
			continue
		}
		archOK := false
		for _, a := range row.Archs {
			archOK = archOK || a == n.Arch
		}
		if !archOK {
			continue
		}
		have := map[string]bool{}
		for _, c := range n.Capabilities {
			have[c] = true
		}
		ok := true
		for _, r := range row.Requires {
			ok = ok && have[r]
		}
		if ok {
			return true
		}
	}
	return false
}

// ListJobs pages through jobs by ID.
func (s *Service) ListJobs(ctx context.Context, after string, limit int) ([]JobRow, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	return s.store.ListJobs(ctx, after, limit)
}

// Events returns a job's history.
func (s *Service) Events(ctx context.Context, id domain.JobID) ([]Event, error) {
	return s.store.Events(ctx, id, 1000)
}

// MaxListed bounds every list a reply carries that is not paginated: the node rows of a
// status snapshot and the keys of a GC report. Counts stay exact past it.
const MaxListed = 500

// ListNodes pages through nodes by ID, like ListJobs.
func (s *Service) ListNodes(ctx context.Context, after string, limit int) ([]NodeRow, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	return s.store.ListNodesPage(ctx, after, limit)
}

// StatusNodes returns the node rows of a status view: at most MaxListed, nodes with a
// session first, then by name; truncated reports that more exist.
func (s *Service) StatusNodes(ctx context.Context) (rows []NodeRow, truncated bool, err error) {
	rows, err = s.store.StatusNodes(ctx, MaxListed+1)
	if err != nil {
		return nil, false, err
	}
	if len(rows) > MaxListed {
		return rows[:MaxListed], true, nil
	}
	return rows, false, nil
}

// ResultURLs are signed GETs for a terminal job's winning files.
type ResultURLs struct {
	Result  domain.Result
	Output  *Signed
	Outcome *Signed
	Logs    []Signed
}

// Result returns the published result with signed GET URLs for its output and logs.
func (s *Service) Result(ctx context.Context, id domain.JobID) (ResultURLs, error) {
	b, _, err := s.obj.Get(ctx, domain.ResultKey(id).String(), domain.MaxResultBytes)
	if errors.Is(err, domain.ErrNotFound) {
		return ResultURLs{}, coded(domain.ErrNotFound, "not_terminal", "job %s has no result yet", id)
	}
	if err != nil {
		return ResultURLs{}, err
	}
	res, err := domain.DecodeResult(b)
	if err != nil {
		return ResultURLs{}, err
	}
	out := ResultURLs{Result: res}
	att := res.WinningAttempt
	if att == nil {
		// For a failed job, show the last attempt's files.
		atts, err := s.store.JobAttempts(ctx, id)
		if err == nil && len(atts) > 0 {
			a := atts[len(atts)-1].AttemptID
			att = &a
		}
	}
	if att == nil {
		return out, nil
	}
	if _, err := s.obj.Head(ctx, domain.OutputKey(id, *att).String()); err == nil {
		sg, err := s.obj.PresignGet(ctx, domain.OutputKey(id, *att).String(), s.cfg.SignedTTL)
		if err != nil {
			return out, err
		}
		out.Output = &sg
	}
	if _, err := s.obj.Head(ctx, domain.OutcomeKey(id, *att).String()); err == nil {
		sg, err := s.obj.PresignGet(ctx, domain.OutcomeKey(id, *att).String(), s.cfg.SignedTTL)
		if err != nil {
			return out, err
		}
		out.Outcome = &sg
	}
	logs, err := s.LogURLs(ctx, id, *att, 0)
	if err != nil {
		return out, err
	}
	out.Logs = logs
	return out, nil
}

// LogURLs lists an attempt's log segments after segment `after` with signed GETs.
func (s *Service) LogURLs(ctx context.Context, id domain.JobID, aid domain.AttemptID, after int) ([]Signed, error) {
	prefix := domain.AttemptPrefix(id, aid) + "log/"
	start := ""
	if after > 0 {
		k, err := domain.LogSegmentKey(id, aid, after)
		if err != nil {
			return nil, err
		}
		start = k.String()
	}
	var out []Signed
	for {
		items, next, err := s.obj.List(ctx, prefix, start, 200)
		if err != nil {
			return nil, err
		}
		for _, it := range items {
			sg, err := s.obj.PresignGet(ctx, it.Key, s.cfg.SignedTTL)
			if err != nil {
				return nil, err
			}
			out = append(out, sg)
		}
		if next == "" || len(out) > 2000 {
			return out, nil
		}
		start = next
	}
}
