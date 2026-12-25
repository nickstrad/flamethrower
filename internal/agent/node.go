package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/vmm"
)

// Config configures a node agent.
type Config struct {
	StateDir     string
	Name         string
	Arch         string
	Capabilities []string
	FCVersion    string
	Capacity     Capacity
	CacheBytes   int64
	DiskReserve  int64
	SelfFence    time.Duration
	DrainTimeout time.Duration
	CallTimeout  time.Duration
	ClaimTimeout time.Duration
	// Clock is the source of every time reading, timer and sleep (nil: RealClock).
	// Call deadlines (CallTimeout, ClaimTimeout) stay on the wall clock.
	Clock Clock
	// Guard, if set, is started for each attempt before anything of it exists on disk,
	// and released after the agent has removed the attempt's directory (and the runner
	// its cgroup). If this process dies in between, the guard removes them (PLAN.md
	// slice 4: nothing is left on a node left down; cmd/flame-agent wires
	// cgroup.Root.StartGuard). nil: no guard (tests with fake runners).
	Guard AttemptGuard
}

// AttemptGuard starts the guard of one attempt's local state: its directory dir and its
// cgroup. release stands the guard down.
type AttemptGuard func(id domain.AttemptID, dir string) (release func(), err error)

// CrashFunc is called at named crash points.
type CrashFunc func(point string)

// ErrSuperseded is returned by Run when another process took over this node ID: the
// agent kills its VMs and exits non-zero without registering again (PLAN.md 2.4).
var ErrSuperseded = errors.New("superseded: another agent took over this node")

// ErrNodeBusy is returned when the node has another live session and this agent cannot
// supersede it.
var ErrNodeBusy = errors.New("node busy: another live session holds this node ID")

// ErrCgroupInUse is returned by LockCgroupRoot when another agent on this host holds the
// cgroup root (the agent exits 3: restarting would only fight it).
var ErrCgroupInUse = errors.New("cgroup root is in use by another agent on this host")

// Why a Complete retry was abandoned (the cause of Node.completing's end).
var (
	errDrainDeadline = errors.New("the drain deadline ended the retry")
	errShuttingDown  = errors.New("the node is shutting down after a fence")
)

// Sweeper kills leftover VMs from a previous life (cgroup.kill, wait, remove).
type Sweeper func(ctx context.Context) ([]string, error)

// Node is one running agent.
type Node struct {
	cp     ControlPlane
	tr     Transfer
	runner vmm.Runner
	cache  *BlobCache
	cfg    Config
	log    *slog.Logger
	crash  CrashFunc
	sweep  Sweeper
	clk    Clock

	nodeID domain.NodeID

	mu           sync.Mutex
	session      domain.SessionID
	seq          int64
	attempts     map[domain.AttemptID]*held
	started      map[domain.AttemptID]bool
	stopped      map[domain.AttemptID]string
	draining     bool
	lastAccepted time.Time
	heartbeat    time.Duration
	fenced       chan error
	drainReq     chan time.Duration // flamed said DRAINING: the time left to the deadline
	wg           sync.WaitGroup

	// completing is the context every Complete call and every backoff sleep between
	// Complete retries runs under. It ends only when the node stops waiting for its
	// attempts: at the drain deadline (drain) or when a fence ends Run. Killing an
	// attempt (a stop, the self-fence) does not end it. See completeAttempt.
	completing      context.Context
	abandonComplete context.CancelCauseFunc
}

type held struct {
	grant  Grant
	cancel context.CancelCauseFunc
	res    Capacity
}

// NewNode builds an agent. Run starts it.
func NewNode(cp ControlPlane, tr Transfer, runner vmm.Runner, cache *BlobCache, cfg Config, log *slog.Logger, crash CrashFunc, sweep Sweeper) *Node {
	if crash == nil {
		crash = func(string) {}
	}
	if cfg.SelfFence == 0 {
		cfg.SelfFence = 8 * time.Second
	}
	if cfg.DrainTimeout == 0 {
		cfg.DrainTimeout = 60 * time.Second
	}
	if cfg.CallTimeout == 0 {
		cfg.CallTimeout = 10 * time.Second
	}
	if cfg.ClaimTimeout == 0 {
		cfg.ClaimTimeout = 30 * time.Second
	}
	cfg.Clock = clockOr(cfg.Clock)
	completing, abandonComplete := context.WithCancelCause(context.Background())
	return &Node{completing: completing, abandonComplete: abandonComplete, cp: cp, tr: tr, runner: runner, cache: cache, cfg: cfg, log: log, crash: crash, sweep: sweep, clk: cfg.Clock,
		attempts: map[domain.AttemptID]*held{}, started: map[domain.AttemptID]bool{}, stopped: map[domain.AttemptID]string{},
		fenced: make(chan error, 1), drainReq: make(chan time.Duration, 1)}
}

// NodeID is this agent's identity.
func (n *Node) NodeID() domain.NodeID { return n.nodeID }

// Session is the current session.
func (n *Node) Session() domain.SessionID { n.mu.Lock(); defer n.mu.Unlock(); return n.session }

func readID(path string) (string, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", false
	}
	return strings.TrimSpace(string(b)), true
}

func writeFileSync(path string, data []byte) error {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// identity loads or creates the node ID and reads the last session ID.
func (n *Node) identity() (*domain.SessionID, error) {
	p := filepath.Join(n.cfg.StateDir, "node_id")
	if s, ok := readID(p); ok {
		id, err := domain.ParseNodeID(s)
		if err != nil {
			return nil, fmt.Errorf("state dir node_id: %w", err)
		}
		n.nodeID = id
	} else {
		n.nodeID = domain.NewNodeID()
		if err := writeFileSync(p, []byte(n.nodeID.String()+"\n")); err != nil {
			return nil, err
		}
	}
	if s, ok := readID(filepath.Join(n.cfg.StateDir, "session_id")); ok {
		if sid, err := domain.ParseSessionID(s); err == nil {
			return &sid, nil
		}
	}
	return nil, nil
}

func (n *Node) register(ctx context.Context, supersedes *domain.SessionID) error {
	sid := domain.NewSessionID()
	req := RegisterReq{NodeID: n.nodeID, SessionID: sid, Name: n.cfg.Name, Arch: n.cfg.Arch,
		Capabilities: n.cfg.Capabilities, FCVersion: n.cfg.FCVersion, Capacity: n.cfg.Capacity, Supersedes: supersedes}
	var resp RegisterResp
	var err error
	for try := 0; ; try++ {
		cctx, cancel := context.WithTimeout(ctx, n.cfg.CallTimeout)
		resp, err = n.cp.Register(cctx, req)
		cancel()
		var fe *FencedError
		if err == nil || errors.As(err, &fe) || ctx.Err() != nil {
			break
		}
		n.log.Warn("register failed; retrying", "err", err)
		if !n.sleepCtx(ctx, backoffDelay(try)) {
			return ctx.Err()
		}
	}
	var fe *FencedError
	if errors.As(err, &fe) && fe.Reason == FenceNodeBusy {
		return ErrNodeBusy
	}
	if err != nil {
		return err
	}
	// Crash points around the session file (docs/knowledge/operating-flamethrower.md):
	// flamed has the new session, the state directory still names the previous one.
	n.crash("agent.after_register")
	if err := writeFileSync(filepath.Join(n.cfg.StateDir, "session_id"), []byte(sid.String()+"\n")); err != nil {
		return err
	}
	n.crash("agent.after_session_file")
	n.mu.Lock()
	n.session, n.seq, n.heartbeat = sid, 0, resp.Heartbeat
	n.lastAccepted = n.clk.Now()
	n.mu.Unlock()
	n.log.Info("registered", "node_id", n.nodeID.String(), "session_id", sid.String())
	return nil
}

func backoffDelay(try int) time.Duration {
	d := 200 * time.Millisecond << min(try, 5)
	return d
}

// sleepCtx waits d on the node's clock, or until ctx ends.
func (n *Node) sleepCtx(ctx context.Context, d time.Duration) bool {
	return sleepClock(ctx, n.clk, d)
}

// Run starts the agent: leftover cleanup, register, heartbeat and claim loops. It
// returns when ctx ends (after draining), or with ErrSuperseded / ErrNodeBusy.
func (n *Node) Run(ctx context.Context) error {
	if err := os.MkdirAll(filepath.Join(n.cfg.StateDir, "attempts"), 0o700); err != nil {
		return err
	}
	unlock, err := lockStateDir(n.cfg.StateDir)
	if err != nil {
		return err
	}
	defer unlock()
	last, err := n.identity()
	if err != nil {
		return err
	}
	// Leftovers from a previous life are killed and removed before anything is reported.
	if n.sweep != nil {
		removed, err := n.sweep(ctx)
		if err != nil {
			return fmt.Errorf("leftover cleanup: %w", err)
		}
		if len(removed) > 0 {
			n.log.Info("killed leftover attempts", "count", len(removed))
		}
	}
	if err := os.RemoveAll(filepath.Join(n.cfg.StateDir, "attempts")); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(n.cfg.StateDir, "attempts"), 0o700); err != nil {
		return err
	}
	if err := n.register(ctx, last); err != nil {
		return err
	}
	work, stopWork := context.WithCancel(context.Background())
	defer stopWork()
	hbDone := make(chan error, 1)
	go func() {
		// Sent from a deferred call so Run still finishes if the loop's goroutine ends
		// at a crash point (the in-process crash of agent_int_test.go ends it with
		// runtime.Goexit; in production a crash point exits the process).
		var err error
		defer func() { hbDone <- err }()
		err = n.heartbeatLoop(work)
	}()
	claimCtx, stopClaims := context.WithCancel(work)
	claimDone := make(chan struct{})
	go func() { defer close(claimDone); n.claimLoop(claimCtx) }()

	var runErr error
	drainFor := n.cfg.DrainTimeout
	select {
	case <-ctx.Done():
	case runErr = <-n.fenced:
	case left := <-n.drainReq:
		// `flame node drain`: the same path as SIGTERM, bounded by the deadline flamed
		// set (PLAN.md section 2.4), then Release, Deregister and exit 0.
		n.log.Info("drain requested by the control plane", "deadline_in", left.String())
		drainFor = min(drainFor, left)
	}
	stopClaims()
	<-claimDone
	if runErr == nil {
		n.drain(drainFor)
		n.mu.Lock()
		sid := n.session
		n.mu.Unlock()
		dctx, cancel := context.WithTimeout(context.Background(), n.cfg.CallTimeout)
		if err := n.cp.Deregister(dctx, sid); err != nil {
			n.log.Warn("deregister", "err", err)
		}
		cancel()
	} else {
		// Superseded (or a fence it could not recover from): the agent exits now. Its
		// VMs are killed and a Complete still being retried is abandoned; flamed put
		// the session's attempts through the loss path when it ended the session.
		n.killAll(vmm.KilledSelfFence)
		n.abandonComplete(errShuttingDown)
		n.wg.Wait()
	}
	stopWork()
	<-hbDone
	return runErr
}

// drain lets running attempts finish for up to timeout, then kills the rest and hands
// them back with Release. An attempt whose outcome is uploaded but whose Complete is
// still being retried at the deadline is abandoned there (completeAttempt), so no retry
// holds the drain past its deadline.
func (n *Node) drain(timeout time.Duration) {
	n.mu.Lock()
	n.draining = true
	n.mu.Unlock()
	done := make(chan struct{})
	go func() { n.wg.Wait(); close(done) }()
	deadline, stop := n.clk.NewTimer(timeout)
	defer stop()
	select {
	case <-done:
		return
	case <-deadline:
	}
	n.killAll(vmm.KilledShutdown)
	n.abandonComplete(errDrainDeadline)
	<-done
}

func (n *Node) killAll(cause vmm.KillCause) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, h := range n.attempts {
		h.cancel(&vmm.KillError{Cause: cause})
	}
}

func (n *Node) free() Capacity {
	n.mu.Lock()
	defer n.mu.Unlock()
	f := n.cfg.Capacity
	for _, h := range n.attempts {
		f.VCPUs -= h.res.VCPUs
		f.MemMiB -= h.res.MemMiB
		f.DiskMiB -= h.res.DiskMiB
	}
	if avail, err := diskFree(n.cfg.StateDir); err == nil {
		mib := int((avail - n.cfg.DiskReserve) >> 20)
		if mib < f.DiskMiB {
			f.DiskMiB = max(mib, 0)
		}
	}
	return f
}

func (n *Node) heartbeatLoop(ctx context.Context) error {
	go n.selfFenceWatch(ctx)
	for {
		n.mu.Lock()
		every := n.heartbeat
		n.mu.Unlock()
		if every <= 0 {
			every = 2 * time.Second
		}
		if !n.sleepCtx(ctx, every) {
			return nil
		}
		n.beat(ctx)
	}
}

// selfFenceCheck is how often selfFenceWatch looks at the time since the last accepted
// heartbeat.
const selfFenceCheck = 250 * time.Millisecond

// selfFenceWatch kills every VM once no heartbeat has been accepted for SelfFence (8 s,
// PLAN.md 2.4), checked every 250 ms on its own: a heartbeat call blocked on a
// black-holed control plane (call timeout 10 s) must not delay the kill past the lease.
func (n *Node) selfFenceWatch(ctx context.Context) {
	tick, stop := n.clk.NewTicker(selfFenceCheck)
	defer stop()
	fenced := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick:
		}
		n.mu.Lock()
		since := n.clk.Now().Sub(n.lastAccepted)
		n.mu.Unlock()
		switch {
		case since <= n.cfg.SelfFence:
			fenced = false
		case !fenced:
			fenced = true
			n.log.Warn("self-fencing: no heartbeat accepted", "since", since.Round(time.Millisecond).String())
			n.killAll(vmm.KilledSelfFence)
		default:
			n.killAll(vmm.KilledSelfFence) // attempts started since are killed too
		}
	}
}

func (n *Node) beat(ctx context.Context) {
	n.mu.Lock()
	n.seq++
	req := HeartbeatReq{SessionID: n.session, Seq: n.seq, Free: Capacity{}}
	for id := range n.attempts {
		req.Holding = append(req.Holding, id)
	}
	for id := range n.started {
		req.Started = append(req.Started, id)
	}
	for id, why := range n.stopped {
		req.Stopped = append(req.Stopped, StoppedAttempt{AttemptID: id, Reason: why})
	}
	sort.Slice(req.Holding, func(i, j int) bool { return req.Holding[i].String() < req.Holding[j].String() })
	sent := n.clk.Now()
	lastAccepted := n.lastAccepted
	n.mu.Unlock()
	req.Free = n.free()

	cctx, cancel := context.WithTimeout(ctx, n.cfg.CallTimeout)
	resp, err := n.cp.Heartbeat(cctx, req)
	cancel()
	var fe *FencedError
	switch {
	case errors.As(err, &fe):
		n.onFenced(ctx, fe.Reason)
		return
	case err != nil:
		if since := n.clk.Now().Sub(lastAccepted); since > n.cfg.SelfFence {
			n.log.Warn("self-fencing: no heartbeat accepted", "since", since.String())
			n.killAll(vmm.KilledSelfFence)
		}
		return
	}
	n.mu.Lock()
	if resp.Accepted {
		n.lastAccepted = sent
		for _, id := range req.Started {
			delete(n.started, id)
		}
		for _, s := range req.Stopped {
			delete(n.stopped, s.AttemptID)
		}
	}
	if resp.Draining && !n.draining {
		n.draining = true
		select {
		case n.drainReq <- resp.DrainIn:
		default:
		}
	}
	for _, id := range resp.Stop {
		if h, ok := n.attempts[id]; ok {
			h.cancel(&vmm.KillError{Cause: vmm.KilledStop})
		}
	}
	n.mu.Unlock()
}

func (n *Node) onFenced(ctx context.Context, reason string) {
	n.log.Warn("fenced", "reason", reason)
	n.killAll(vmm.KilledSelfFence)
	if reason == FenceSuperseded {
		select {
		case n.fenced <- ErrSuperseded:
		default:
		}
		return
	}
	// expired / unknown_session: nothing is live to collide with; register anew.
	n.wg.Wait()
	n.mu.Lock()
	n.stopped = map[domain.AttemptID]string{}
	n.started = map[domain.AttemptID]bool{}
	n.mu.Unlock()
	if err := n.register(ctx, nil); err != nil {
		select {
		case n.fenced <- err:
		default:
		}
	}
}

func (n *Node) claimLoop(ctx context.Context) {
	for try := 0; ctx.Err() == nil; {
		n.mu.Lock()
		draining, sid := n.draining, n.session
		n.mu.Unlock()
		free := n.free()
		if draining || free.VCPUs <= 0 || free.MemMiB <= 0 {
			n.sleepCtx(ctx, 500*time.Millisecond)
			continue
		}
		cid := domain.NewClaimID()
		var grants []Grant
		var err error
		// Repeat one claim_id until it is answered: a lost reply loses nothing.
		for ctx.Err() == nil {
			cctx, cancel := context.WithTimeout(ctx, n.cfg.ClaimTimeout)
			grants, err = n.cp.Claim(cctx, sid, cid, free)
			cancel()
			var fe *FencedError
			if err == nil || errors.As(err, &fe) {
				break
			}
			n.log.Warn("claim failed; retrying", "err", err)
			n.sleepCtx(ctx, backoffDelay(try))
			try++
		}
		if err != nil {
			n.sleepCtx(ctx, time.Second)
			continue
		}
		try = 0
		for _, g := range grants {
			n.start(g)
		}
		if len(grants) == 0 {
			n.sleepCtx(ctx, 250*time.Millisecond)
		}
	}
}

func (n *Node) start(g Grant) {
	actx, cancel := context.WithCancelCause(context.Background())
	r := g.Spec.Resources
	n.mu.Lock()
	n.attempts[g.AttemptID] = &held{grant: g, cancel: cancel, res: Capacity{VCPUs: r.VCPUs, MemMiB: r.MemMiB, DiskMiB: r.DiskMiB()}}
	n.mu.Unlock()
	n.wg.Add(1)
	go func() {
		defer n.wg.Done()
		defer cancel(nil)
		n.runGrant(actx, g)
	}()
}

// guardAttempt starts the attempt's guard and returns its release. A guard that cannot
// start is logged and the attempt runs without it: the state is then still removed on
// every path this process lives through, and at its next start.
func (n *Node) guardAttempt(id domain.AttemptID, dir string, log *slog.Logger) func() {
	if n.cfg.Guard == nil {
		return func() {}
	}
	abs, err := filepath.Abs(dir)
	if err == nil {
		var release func()
		if release, err = n.cfg.Guard(id, abs); err == nil {
			return release
		}
	}
	log.Warn("attempt guard not started", "err", err)
	return func() {}
}

func (n *Node) forget(id domain.AttemptID) {
	n.mu.Lock()
	delete(n.attempts, id)
	n.mu.Unlock()
}

// runGrant stages, runs, collects and completes one attempt (PLAN.md section 4).
func (n *Node) runGrant(ctx context.Context, g Grant) {
	log := n.log.With("attempt_id", g.AttemptID.String(), "job_id", g.Spec.JobID.String())
	dir := filepath.Join(n.cfg.StateDir, "attempts", g.AttemptID.String())
	// Deferred calls run last-first: the directory is removed, then the guard released.
	defer n.guardAttempt(g.AttemptID, dir, log)()
	defer os.RemoveAll(dir)
	n.mu.Lock()
	sid := n.session
	n.mu.Unlock()

	// Stage.
	sctx, scancel := budgetContext(ctx, n.clk, g.StageBudget)
	var pinned []domain.Digest
	defer func() {
		for _, d := range pinned {
			n.cache.Release(d)
		}
	}()
	var stageErr error
	img := Image{BootArgs: g.BootArgs}
	var inputs []InputFile
	for _, b := range g.Blobs {
		if err := n.cache.Acquire(sctx, b); err != nil {
			stageErr = err
			break
		}
		pinned = append(pinned, b.Digest)
		switch b.Role {
		case "kernel":
			img.Kernel = n.cache.Path(b.Digest)
		case "rootfs":
			img.Rootfs = n.cache.Path(b.Digest)
		case "input":
			inputs = append(inputs, InputFile{Name: b.Name, Path: n.cache.Path(b.Digest)})
		}
	}
	scancel()
	started, ended := n.clk.Now(), n.clk.Now()
	var rep AttemptReport
	var liveDone map[string]bool
	if stageErr != nil {
		if cause := context.Cause(ctx); cause != nil {
			n.reportStopped(g.AttemptID, cause)
			return
		}
		ev := domain.HostStageTimeout
		if errors.Is(stageErr, ErrBlobCorrupt) {
			ev = domain.HostBlobCorrupt
		}
		log.Warn("stage failed", "err", stageErr)
		rep.Class = domain.Classify(ev, domain.DriveNotCommitted, 0)
	} else {
		n.mu.Lock()
		n.started[g.AttemptID] = true
		n.mu.Unlock()
		r := g.Spec.Resources
		plan := AttemptPlan{
			AttemptID: g.AttemptID, Image: img, Command: g.Spec.Command, Env: g.Spec.Env, Inputs: inputs,
			Resources:  Resources{VCPUs: r.VCPUs, MemMiB: r.MemMiB, ScratchMiB: r.ScratchMiB, OutputMiB: r.OutputMiB, LogMiB: r.LogMiB},
			RunTimeout: g.RunBudget, Dir: dir, Clock: n.clk,
		}
		live := n.startLiveLogs(ctx, sid, g.AttemptID)
		plan.LogFlush, plan.OnSegment = liveLogFlush, live.add
		var err error
		rep, err = RunAttempt(ctx, n.runner, plan)
		liveDone = live.finish()
		if err != nil {
			log.Warn("runner failed", "err", err)
			n.reportStoppedReason(g.AttemptID, domain.ReasonRunnerFailed)
			return
		}
		started, ended = rep.Started, rep.Ended
		if rep.Class.Stopped {
			n.reportStoppedReason(g.AttemptID, rep.Class.Reason)
			return
		}
	}
	n.crash("agent.before_upload")
	// Collect.
	cctx, ccancel := budgetContext(ctx, n.clk, g.CollectBudget)
	defer ccancel()
	o := domain.Outcome{Version: 1, JobID: g.Spec.JobID, AttemptID: g.AttemptID, NodeID: n.nodeID, SessionID: sid,
		State: rep.Class.State, Reason: rep.Class.Reason, ExitCode: rep.ExitCode, CommandStarted: stageErr == nil,
		StartedAt: started.UTC(), EndedAt: ended.UTC(), LogSegments: rep.LogSegments, LogBytes: rep.LogRecorded,
		LogTruncated: rep.LogTruncated, LogDropped: rep.LogDropped, OutputLen: rep.OutputLen, Entries: rep.Entries}
	if rep.OutputPath != "" {
		d := rep.OutputDigest
		o.OutputDigest = &d
	}
	if err := n.upload(cctx, sid, g, dir, rep, o, liveDone); err != nil {
		if cause := context.Cause(ctx); cause != nil {
			n.reportStopped(g.AttemptID, cause)
			return
		}
		log.Warn("collect failed", "err", err)
		n.reportStoppedReason(g.AttemptID, domain.ReasonCollectTimeout)
		return
	}
	n.crash("agent.before_complete")
	if n.completeAttempt(log, sid, g.AttemptID, o) {
		n.forget(g.AttemptID)
	}
}

// completeAttempt calls Complete for an attempt whose outcome is uploaded, repeating it
// until a definite answer (PLAN.md section 2.3, late success). It reports whether the
// retry ended by itself: answered, refused, or out of tries.
//
// The calls and the backoff sleeps run under n.completing, not the attempt's context: a
// kill of the attempt (a stop, the self-fence) must not end them, because the outcome
// is already in the bucket and Complete is how flamed hears of it at once. Only the
// node giving up on its attempts ends them: the drain deadline, or the exit after a
// fence. Then the retry is abandoned at once, a call in flight included, and false is
// returned. The attempt is not forgotten and not reported stopped: it stays in
// `holding`, as an attempt without an answer to Complete does (section 2.4), until the
// session ends.
//
// What flamed then does with the uploaded outcome depends on what it had already done
// with the attempt, which the agent cannot see (section 2.3, late success). The loss
// path reads outcome.json once per attempt, when it declares the attempt LOST.
//   - Still live there (LEASED or RUNNING; the usual case, since heartbeats named it):
//     it is declared LOST when the session ends, at Deregister after a drain or at the
//     session TTL if Deregister cannot reach flamed either, and the outcome is read
//     then. A success wins if the job is undecided.
//   - Already declared LOST and settled before the outcome landed (its own lease ran
//     out, or the session was expired, evicted or superseded first): nothing reads the
//     outcome again. Complete was its only way in (D11), and abandoning it gives that
//     up: the attempt stays charged and the job runs again. This is the accepted price
//     of a drain that ends on its deadline; the retry is not extended past it.
func (n *Node) completeAttempt(log *slog.Logger, sid domain.SessionID, id domain.AttemptID, o domain.Outcome) bool {
	for try := 0; ; try++ {
		cctx, cancel := context.WithTimeout(n.completing, n.cfg.CallTimeout)
		resp, err := n.cp.Complete(cctx, sid, id)
		cancel()
		if err == nil {
			log.Info("completed", "state", string(o.State), "reason", o.Reason, "recorded", resp.Recorded)
			return true
		}
		if errors.Is(err, domain.ErrValidation) || errors.Is(err, domain.ErrConflict) {
			log.Warn("complete refused", "err", err)
			return true
		}
		abandoned := n.completing.Err() != nil
		if !abandoned && try > 50 {
			log.Warn("complete: giving up", "err", err)
			return true
		}
		if abandoned || !n.sleepCtx(n.completing, backoffDelay(try)) {
			log.Warn("complete abandoned: "+context.Cause(n.completing).Error(), "tries", try+1, "last_err", err,
				"outcome", "uploaded, not acknowledged by flamed",
				"next", "if flamed still holds the attempt live, its loss path reads the outcome when the session ends; "+
					"if flamed had already declared it LOST, the outcome is not read again and the job is rerun")
			return false
		}
	}
}

func (n *Node) reportStopped(id domain.AttemptID, cause error) {
	reason := domain.ReasonStopped
	if vmm.CauseOf(cause) == vmm.KilledSelfFence {
		reason = domain.ReasonSelfFenced
	}
	n.reportStoppedReason(id, reason)
}

func (n *Node) reportStoppedReason(id domain.AttemptID, reason string) {
	n.mu.Lock()
	draining := n.draining
	sid := n.session
	n.mu.Unlock()
	if draining && reason == domain.ReasonStopped {
		ctx, cancel := context.WithTimeout(context.Background(), n.cfg.CallTimeout)
		err := n.cp.Release(ctx, sid, id)
		cancel()
		if err == nil {
			n.forget(id)
			return
		}
	}
	n.mu.Lock()
	n.stopped[id] = reason
	delete(n.started, id)
	delete(n.attempts, id)
	n.mu.Unlock()
}

// upload writes output.tar, the log segments, then outcome.json (last), each
// create-if-absent through a signed URL. A 412 means an earlier try of the same write
// landed: attempt IDs are never reused and only this attempt's agent gets URLs for its
// prefix; flamed re-verifies output.tar against the outcome at Complete.
func (n *Node) upload(ctx context.Context, sid domain.SessionID, g Grant, dir string, rep AttemptReport, o domain.Outcome, done map[string]bool) error {
	var names []string
	if rep.OutputPath != "" {
		names = append(names, "output.tar")
	}
	for i := 1; i <= rep.LogSegments; i++ {
		if name := fmt.Sprintf("log/%06d.log", i); !done[name] {
			names = append(names, name)
		}
	}
	names = append(names, "outcome.json")
	var urls map[string]SignedURL
	var err error
	for try := 0; try < 8; try++ {
		urls, err = n.cp.Uploads(ctx, sid, g.AttemptID, names)
		if err == nil || ctx.Err() != nil {
			break
		}
		var fe *FencedError
		if errors.As(err, &fe) {
			return err
		}
		n.sleepCtx(ctx, backoffDelay(try))
	}
	if err != nil {
		return err
	}
	put := func(name string, path string, body []byte) error {
		u, ok := urls[name]
		if !ok {
			return fmt.Errorf("no upload URL for %s", name)
		}
		for try := 0; ; try++ {
			var err error
			if path != "" {
				var f *os.File
				f, err = os.Open(path)
				if err == nil {
					var st os.FileInfo
					st, err = f.Stat()
					if err == nil {
						err = n.tr.Put(ctx, u, f, st.Size())
					}
					f.Close()
				}
			} else {
				err = n.tr.Put(ctx, u, bytes.NewReader(body), int64(len(body)))
			}
			if err == nil || errors.Is(err, domain.ErrConflict) {
				return nil
			}
			if try >= 6 || ctx.Err() != nil {
				return fmt.Errorf("upload %s: %w", name, err)
			}
			n.sleepCtx(ctx, backoffDelay(try))
		}
	}
	if rep.OutputPath != "" {
		if err := put("output.tar", rep.OutputPath, nil); err != nil {
			return err
		}
	}
	for i := 1; i <= rep.LogSegments; i++ {
		name := fmt.Sprintf("log/%06d.log", i)
		if done[name] {
			continue
		}
		if err := put(name, filepath.Join(dir, "log", fmt.Sprintf("%06d.log", i)), nil); err != nil {
			return err
		}
	}
	n.crash("agent.before_outcome")
	return put("outcome.json", "", domain.Encode(o))
}

// liveLogFlush is how often a running attempt's console is sealed into a segment and
// uploaded, so `flame job logs -f` follows it (PLAN.md slice 6).
const liveLogFlush = 2 * time.Second

// liveLogs uploads sealed log segments while the VM runs. It never blocks the console:
// a segment that cannot be queued, or whose upload fails, is sent again by the final
// upload, which skips only the segments confirmed here.
type liveLogs struct {
	n       *Node
	ctx     context.Context
	sid     domain.SessionID
	aid     domain.AttemptID
	ch      chan liveSeg
	wg      sync.WaitGroup
	mu      sync.Mutex
	done    map[string]bool
	closing bool
}

type liveSeg struct {
	seq  int
	path string
}

func (n *Node) startLiveLogs(ctx context.Context, sid domain.SessionID, aid domain.AttemptID) *liveLogs {
	l := &liveLogs{n: n, ctx: ctx, sid: sid, aid: aid, ch: make(chan liveSeg, 256), done: map[string]bool{}}
	l.wg.Add(1)
	go l.run()
	return l
}

func (l *liveLogs) add(seq int, path string) {
	select {
	case l.ch <- liveSeg{seq, path}:
	default:
	}
}

func (l *liveLogs) run() {
	defer l.wg.Done()
	for s := range l.ch {
		l.mu.Lock()
		closing := l.closing
		l.mu.Unlock()
		if closing || l.ctx.Err() != nil {
			continue // the final upload sends it
		}
		name := fmt.Sprintf("log/%06d.log", s.seq)
		ctx, cancel := context.WithTimeout(l.ctx, l.n.cfg.CallTimeout)
		err := l.put(ctx, name, s.path)
		cancel()
		if err == nil {
			l.mu.Lock()
			l.done[name] = true
			l.mu.Unlock()
		}
	}
}

func (l *liveLogs) put(ctx context.Context, name, path string) error {
	urls, err := l.n.cp.Uploads(ctx, l.sid, l.aid, []string{name})
	if err != nil {
		return err
	}
	u, ok := urls[name]
	if !ok {
		return fmt.Errorf("no upload URL for %s", name)
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	err = l.n.tr.Put(ctx, u, f, st.Size())
	if errors.Is(err, domain.ErrConflict) {
		return nil // an earlier try landed
	}
	return err
}

// finish waits for queued uploads and returns the segments that are in the bucket.
func (l *liveLogs) finish() map[string]bool {
	l.mu.Lock()
	l.closing = true
	l.mu.Unlock()
	close(l.ch)
	l.wg.Wait()
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.done
}
