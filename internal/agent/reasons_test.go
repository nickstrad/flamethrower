// Story: an attempt's failure reason names what failed (PLAN.md D32).
//
// What these tests prove: a stage step that fails before its budget ends is FAILED
// stage_failed and only a stage budget that runs out is stage_timeout; a collect step
// that fails before its budget ends is reported collect_failed and only a collect budget
// that runs out is collect_timeout; a link in /work/out is FAILED output_invalid (the
// guest commits an invalid record), not guest_crashed; a 412 on the agent's own PUT is
// followed by a HEAD: the same size is its own earlier write and the attempt goes on, a
// different size fails the attempt artifact_conflict (an outcome when the conflict is on
// output.tar, a stop report when it is on outcome.json itself).
// How they probe: the real Node, BlobCache and RunAttempt with the scripted runner, a
// fake control plane that hands out one grant and records what comes back (Complete,
// the heartbeat's stopped list), and an in-memory bucket behind a fake Transfer with
// create-if-absent PUTs and HEADs. Time runs on a clock fifty times faster than the
// wall clock, so retries and budgets end in fractions of a second. A guest that mimics
// flame-init (guestio.WriteDrive over a tree holding a symlink, its error only logged)
// stands in for the real guest.
// What they do not prove: the real guest on a real VM (demo-s1's output_link row and the
// runner contract suite's output_link case do), or what flamed does with each reason
// (the control plane's tests and demo-s2).
package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/guestio"
	"github.com/nickstrad/flamethrower/internal/vmm"
	"github.com/nickstrad/flamethrower/internal/vmm/vmmtest"
)

// fastClock runs scale times faster than the wall clock.
type fastClock struct {
	scale     time.Duration
	base, now time.Time
}

func newFastClock(scale time.Duration) *fastClock {
	return &fastClock{scale: scale, base: time.Now(), now: time.Date(2026, 12, 25, 0, 0, 0, 0, time.UTC)}
}

func (c *fastClock) Now() time.Time { return c.now.Add(time.Since(c.base) * c.scale) }

func (c *fastClock) NewTimer(d time.Duration) (<-chan time.Time, func() bool) {
	t := time.NewTimer(d / c.scale)
	return t.C, t.Stop
}

func (c *fastClock) NewTicker(d time.Duration) (<-chan time.Time, func()) {
	if d/c.scale <= 0 {
		d = c.scale
	}
	t := time.NewTicker(d / c.scale)
	return t.C, t.Stop
}

// memBucket is the bucket behind the fake Transfer: URLs are keys.
type memBucket struct {
	mu      sync.Mutex
	objs    map[string][]byte
	getErr  map[string]error // every Get of that key fails so
	putErr  map[string]error // every Put of that key fails so
	hangGet map[string]bool  // Get blocks until its ctx ends
	hangPut map[string]bool  // Put blocks until its ctx ends
	heads   int
}

func newMemBucket() *memBucket {
	return &memBucket{objs: map[string][]byte{}, getErr: map[string]error{}, putErr: map[string]error{},
		hangGet: map[string]bool{}, hangPut: map[string]bool{}}
}

func (b *memBucket) Get(ctx context.Context, u SignedURL, w io.Writer, maxBytes int64) (int64, error) {
	b.mu.Lock()
	body, ok := b.objs[u.URL]
	err, hang := b.getErr[u.URL], b.hangGet[u.URL]
	b.mu.Unlock()
	if hang {
		<-ctx.Done()
		return 0, ctx.Err()
	}
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, fmt.Errorf("%w: signed get: 404", domain.ErrNotFound)
	}
	n, err := w.Write(body)
	return int64(n), err
}

func (b *memBucket) Put(ctx context.Context, u SignedURL, r io.Reader, size int64) error {
	body, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	b.mu.Lock()
	perr, hang := b.putErr[u.URL], b.hangPut[u.URL]
	b.mu.Unlock()
	if hang {
		<-ctx.Done()
		return ctx.Err()
	}
	if perr != nil {
		return perr
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.objs[u.URL]; ok {
		return fmt.Errorf("%w: signed put: object exists", domain.ErrConflict)
	}
	b.objs[u.URL] = body
	return nil
}

func (b *memBucket) Head(_ context.Context, u SignedURL) (int64, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.heads++
	body, ok := b.objs[u.URL]
	if !ok {
		return 0, fmt.Errorf("%w: signed head: 404", domain.ErrNotFound)
	}
	return int64(len(body)), nil
}

func (b *memBucket) put(key string, body []byte) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.objs[key] = body
}

func (b *memBucket) get(key string) ([]byte, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	body, ok := b.objs[key]
	return body, ok
}

// oneGrantCP hands out its grant once and records what comes back.
type oneGrantCP struct {
	drainCP
	grant Grant

	mu        sync.Mutex
	handed    bool
	stopped   map[domain.AttemptID]string
	completed map[domain.AttemptID]bool
}

func (c *oneGrantCP) Heartbeat(_ context.Context, req HeartbeatReq) (HeartbeatResp, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, s := range req.Stopped {
		c.stopped[s.AttemptID] = s.Reason
	}
	return HeartbeatResp{Accepted: true, Lease: 10 * time.Second}, nil
}

func (c *oneGrantCP) Claim(ctx context.Context, _ domain.SessionID, _ domain.ClaimID, _ Capacity) ([]Grant, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.handed {
		return nil, nil
	}
	c.handed = true
	return []Grant{c.grant}, nil
}

func attemptKey(aid domain.AttemptID, name string) string {
	return "attempt/" + aid.String() + "/" + name
}

func (c *oneGrantCP) Uploads(_ context.Context, _ domain.SessionID, aid domain.AttemptID, names []string) (map[string]SignedURL, error) {
	out := map[string]SignedURL{}
	for _, n := range names {
		k := attemptKey(aid, n)
		out[n] = SignedURL{Method: "PUT", URL: k, Head: &SignedURL{Method: "HEAD", URL: k}}
	}
	return out, nil
}

func (c *oneGrantCP) Complete(_ context.Context, _ domain.SessionID, aid domain.AttemptID) (CompleteResp, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.completed[aid] = true
	return CompleteResp{Recorded: true}, nil
}

// ended reports whether the attempt was completed, or the stop reason it was reported with.
func (c *oneGrantCP) ended(aid domain.AttemptID) (completed bool, stopped string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.completed[aid], c.stopped[aid]
}

// reasonsRig is one agent run with one grant.
type reasonsRig struct {
	bucket *memBucket
	cp     *oneGrantCP
	runner vmm.Runner
	grant  Grant
}

func newReasonsRig(t *testing.T, beh vmmtest.Behaviour) *reasonsRig {
	t.Helper()
	b := newMemBucket()
	var blobs []BlobRef
	for _, role := range []string{"kernel", "rootfs"} {
		body := []byte("scripted " + role)
		d := domain.DigestFromSum(sha256.Sum256(body))
		b.put("blob/"+role, body)
		blobs = append(blobs, BlobRef{Role: role, Digest: d, Size: int64(len(body)), Get: SignedURL{Method: "GET", URL: "blob/" + role}})
	}
	g := Grant{AttemptID: domain.NewAttemptID(), Lease: 10 * time.Second,
		Spec: domain.Spec{Version: 1, JobID: domain.NewJobID(), Command: []string{"scripted"},
			Resources: domain.Resources{VCPUs: 1, MemMiB: 128, ScratchMiB: 16, OutputMiB: 4, LogMiB: 1}},
		StageBudget: 120 * time.Second, RunBudget: 60 * time.Second, CollectBudget: 120 * time.Second, Blobs: blobs}
	return &reasonsRig{bucket: b, cp: &oneGrantCP{grant: g, stopped: map[domain.AttemptID]string{}, completed: map[domain.AttemptID]bool{}},
		runner: &vmmtest.Runner{Script: func(vmmtest.GuestJob, map[string][]byte) vmmtest.Behaviour { return beh }}, grant: g}
}

// run starts the agent, waits until the grant was completed or reported stopped, stops
// the agent and returns the outcome written (nil if none) and the stop reason ("" if none).
func (r *reasonsRig) run(t *testing.T) (*domain.Outcome, string) {
	t.Helper()
	clk := newFastClock(50)
	dir := t.TempDir()
	cache, err := NewBlobCache(filepath.Join(dir, "cache"), 1<<30, r.bucket)
	if err != nil {
		t.Fatal(err)
	}
	cache.UseClock(clk)
	if vr, ok := r.runner.(*vmmtest.Runner); ok {
		vr.Clock = clk
	}
	n := NewNode(r.cp, r.bucket, r.runner, cache, Config{StateDir: filepath.Join(dir, "state"), Name: "reasons-test",
		Arch: domain.ArchAMD64, Capacity: Capacity{VCPUs: 4, MemMiB: 4096, DiskMiB: 1024}, SelfFence: time.Hour,
		DrainTimeout: time.Second, Clock: clk},
		slog.New(slog.NewTextHandler(io.Discard, nil)), nil, nil)
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- n.Run(ctx) }()
	aid := r.grant.AttemptID
	deadline := time.Now().Add(20 * time.Second)
	var completed bool
	var stopped string
	for {
		completed, stopped = r.cp.ended(aid)
		if completed || stopped != "" {
			break
		}
		if time.Now().After(deadline) {
			stop()
			<-done
			t.Fatalf("attempt neither completed nor reported stopped after 20 s")
		}
		time.Sleep(5 * time.Millisecond)
	}
	stop()
	if err := <-done; err != nil {
		t.Fatalf("Run: %v", err)
	}
	if stopped != "" {
		return nil, stopped
	}
	b, ok := r.bucket.get(attemptKey(aid, "outcome.json"))
	if !ok {
		t.Fatalf("completed without an outcome.json")
	}
	o, err := domain.DecodeOutcome(b)
	if err != nil {
		t.Fatalf("outcome: %v", err)
	}
	return &o, ""
}

func wantOutcome(t *testing.T, o *domain.Outcome, stopped string, state domain.AttemptState, reason string) {
	t.Helper()
	if o == nil {
		t.Fatalf("no outcome (reported stopped %q); want %s %s", stopped, state, reason)
	}
	if o.State != state || o.Reason != reason {
		t.Fatalf("outcome %s %s; want %s %s", o.State, o.Reason, state, reason)
	}
}

func wantStopped(t *testing.T, o *domain.Outcome, stopped, reason string) {
	t.Helper()
	if o != nil {
		t.Fatalf("outcome %s %s written; want a stop report %q", o.State, o.Reason, reason)
	}
	if stopped != reason {
		t.Fatalf("reported stopped %q; want %q", stopped, reason)
	}
}

var okFiles = map[string][]byte{"result.txt": []byte("hello from the scripted guest\n")}

// Pins: D32 (stage_failed).
func TestStageStepFailingFastIsStageFailed(t *testing.T) {
	r := newReasonsRig(t, vmmtest.Behaviour{Files: okFiles})
	r.bucket.getErr["blob/kernel"] = fmt.Errorf("%w: signed get: HTTP 403", domain.ErrInfrastructure)
	o, stopped := r.run(t)
	wantOutcome(t, o, stopped, domain.AttemptFailed, domain.ReasonStageFailed)
	if o.CommandStarted {
		t.Fatal("command_started is true for an attempt that never staged")
	}
}

// Pins: D32 (stage_timeout means the budget ran out).
func TestStageBudgetRunningOutIsStageTimeout(t *testing.T) {
	r := newReasonsRig(t, vmmtest.Behaviour{Files: okFiles})
	r.bucket.hangGet["blob/rootfs"] = true
	r.grant.StageBudget = 10 * time.Second
	r.cp.grant = r.grant
	o, stopped := r.run(t)
	wantOutcome(t, o, stopped, domain.AttemptFailed, domain.ReasonStageTimeout)
}

// Pins: D32 (collect_failed).
func TestCollectStepFailingFastIsCollectFailed(t *testing.T) {
	r := newReasonsRig(t, vmmtest.Behaviour{Files: okFiles})
	r.bucket.putErr[attemptKey(r.grant.AttemptID, "output.tar")] = fmt.Errorf("%w: signed put: HTTP 500", domain.ErrInfrastructure)
	o, stopped := r.run(t)
	wantStopped(t, o, stopped, domain.ReasonCollectFailed)
}

// Pins: D32 (collect_timeout means the budget ran out).
func TestCollectBudgetRunningOutIsCollectTimeout(t *testing.T) {
	r := newReasonsRig(t, vmmtest.Behaviour{Files: okFiles})
	r.bucket.hangPut[attemptKey(r.grant.AttemptID, "outcome.json")] = true
	r.grant.CollectBudget = 10 * time.Second
	r.cp.grant = r.grant
	o, stopped := r.run(t)
	wantStopped(t, o, stopped, domain.ReasonCollectTimeout)
}

// initLike is a guest that does what flame-init does after the command: pack /work/out
// onto the output drive with guestio.WriteDrive, and only log an error.
type initLike struct{ build func(out string) error }

func (g initLike) Run(ctx context.Context, spec vmm.Spec) (vmm.Result, error) {
	res := vmm.Result{VMMExit: -1, Started: time.Now()}
	out := filepath.Join(spec.Dir, "guest-out")
	if err := os.MkdirAll(out, 0o755); err != nil {
		return res, err
	}
	if err := g.build(out); err != nil {
		return res, err
	}
	f, err := os.OpenFile(spec.OutputDrive, os.O_RDWR, 0)
	if err != nil {
		return res, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return res, err
	}
	if _, err := guestio.WriteDrive(f, spec.AttemptID, 0, out, st.Size(), guestio.DefaultLimits()); err != nil {
		fmt.Fprintf(spec.Console, "flame-init: commit output: %v\n", err) // what flame-init does with it
	}
	res.Ended, res.VMMExit = time.Now(), 0
	return res, nil
}

// Pins: D32 (output_invalid for a link in /work/out), PLAN.md section 4.1 row 5.
func TestLinkInWorkOutIsOutputInvalid(t *testing.T) {
	r := newReasonsRig(t, vmmtest.Behaviour{})
	r.runner = initLike{build: func(out string) error {
		if err := os.WriteFile(filepath.Join(out, "real.txt"), []byte("x"), 0o644); err != nil {
			return err
		}
		return os.Symlink("/etc/passwd", filepath.Join(out, "link"))
	}}
	o, stopped := r.run(t)
	wantOutcome(t, o, stopped, domain.AttemptFailed, domain.ReasonOutputInvalid)
	if o.OutputDigest != nil {
		t.Fatal("an invalid output was published with a digest")
	}
	if _, ok := r.bucket.get(attemptKey(r.grant.AttemptID, "output.tar")); ok {
		t.Fatal("output.tar uploaded for an invalid output")
	}
}

// Pins: D32 (a 412 on output.tar with the same size is the agent's own earlier write).
func TestConflictSameSizeIsOwnWrite(t *testing.T) {
	r := newReasonsRig(t, vmmtest.Behaviour{Files: okFiles})
	// What the scripted guest's output.tar will be, written first as if by an earlier
	// try whose reply was lost.
	tarBytes := scriptedOutputTar(t, okFiles)
	r.bucket.put(attemptKey(r.grant.AttemptID, "output.tar"), tarBytes)
	o, stopped := r.run(t)
	wantOutcome(t, o, stopped, domain.AttemptSucceeded, domain.ReasonOK)
	if r.bucket.heads == 0 {
		t.Fatal("the 412 was not followed by a HEAD")
	}
}

// Pins: D32 (artifact_conflict).
func TestConflictDifferentSizeIsArtifactConflict(t *testing.T) {
	r := newReasonsRig(t, vmmtest.Behaviour{Files: okFiles})
	r.bucket.put(attemptKey(r.grant.AttemptID, "output.tar"), []byte("someone else's bytes"))
	o, stopped := r.run(t)
	wantOutcome(t, o, stopped, domain.AttemptFailed, domain.ReasonArtifactConflict)
	if o.OutputDigest != nil {
		t.Fatal("an attempt that lost its output key still names an output digest")
	}
}

// Pins: D32 (artifact_conflict on outcome.json itself: no outcome can be written).
func TestConflictOnOutcomeIsReportedStopped(t *testing.T) {
	r := newReasonsRig(t, vmmtest.Behaviour{Files: okFiles})
	r.bucket.put(attemptKey(r.grant.AttemptID, "outcome.json"), []byte(`{"not":"ours"}`))
	_, stopped := r.run(t)
	if stopped != domain.ReasonArtifactConflict {
		t.Fatalf("reported stopped %q; want %q", stopped, domain.ReasonArtifactConflict)
	}
}

// scriptedOutputTar is the payload the scripted guest commits for files.
func scriptedOutputTar(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var entries []guestio.Entry
	for name, data := range files {
		entries = append(entries, guestio.Entry{Name: name, Mode: 0o644, Data: data})
	}
	dir := t.TempDir()
	for _, e := range entries {
		if err := os.WriteFile(filepath.Join(dir, e.Name), e.Data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var buf bytes.Buffer
	if _, err := guestio.PackDir(&buf, dir, guestio.DefaultLimits()); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
