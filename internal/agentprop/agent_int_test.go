// Story: the node agent keeps the promises of PLAN.md section 2.4 against the real
// control plane, whatever order drains, fences, stalls, faults, restarts and crashes
// come in.
//
// What this test proves (strengthening step 3 of the DST/TLA+ analysis): with the real
// agent.Node talking to the real control.Service through the real httpapi server and
// client, on real Postgres, with the scripted runner and one manual clock for both
// sides, after every generated action:
//   - self-fence: no VM runs more than SelfFence (plus two 250 ms watch ticks) of clock
//     time past the last heartbeat its agent instance had accepted (Fable review a2);
//   - I2: no job has two live attempts in Postgres;
//   - no VM of a dead or exited agent instance is running;
//   - the stage and collect budgets: a staging fetch or outcome upload held by a drawn
//     hang ends within its budget of clock time (the agent's own timer, PLAN.md 2.4;
//     strengthening review finding 2), and such attempts end stage_timeout and
//     collect_timeout;
//
// and for the actions that make a promise:
//   - a collect budget that ran out: flamed records the attempt stopped:collect_timeout
//     within a heartbeat (the stop report rides the next one), and a stage budget that
//     ran out: stage_timeout, with no more clock time (both waited for by their scenario,
//     so a run's coverage of them does not depend on what the case drew next);
//   - drain (`flame node drain` = Service.Drain): the agent stops by itself, Run returns
//     nil, the node is LEFT and holds no live attempt (Fable review finding 3);
//   - evict / session expiry: the agent kills its VMs, keeps running and registers a new
//     session; superseded: Run returns ErrSuperseded and every VM is dead;
//   - a restart (kill -9) or a crash at agent.after_session_file or agent.after_register
//     registers again at once (the session file is written before Register, PLAN.md
//     section 13.1);
//
// and after the repair phase (faults stop, the agent is up): every job is terminal with
// a result, no attempt is live and no VM runs, so every grant ended as Complete, a stop
// report or Release.
// How it probes: three subtests, each with its group of scenario actions (each forces one
// region: a VM carried past SelfFence, a drain, evict, supersede and restart with running
// VMs, each crash point, each budget run out, a transfer fault) run in a drawn order
// among random actions, then rapid.T.Repeat over the random actions. A scenario returns
// only when its region was reached and fails the case if it was not: the fence scenario
// in every case carries a VM whose guest would outlast the stall across SelfFence and
// sees it killed there, the drain scenario acts on a VM whose guest would outlast the
// drain bound, the evict and supersede scenarios look at the VM they chose one heartbeat
// (and two steps) after its session ended and fail unless it was killed by then, long
// before its guest's own end and before the self-fence watch was due
// (prepvm_edge_int_test.go), and a
// scenario whose job must wait its turn waits as long as the queue before it can take
// (queueBound), not a fixed time. A coverage verdict
// (coverage_test.go) fails the test if the cases together missed a required region, and
// the gate reads its line (Fable's review of the strengthening build, finding 1).
// Goroutines are real, so after each
// step of the clock the test waits for quiescence by polling in real time (bounded),
// then checks. An oracle that fails first waits again in real time without moving the
// clock, so a slow host cannot fail it. A crash point or kill -9 makes the instance dead
// to the world (its calls, transfers and VMs fail, its clock scope runs out, the
// goroutine at a crash point ends with runtime.Goexit), then a new Node starts on the
// same state directory. Skips unless FLAME_TEST_PG_URL is set (make test-int).
// What it does not prove: anything about Firecracker or real VMs, wall-clock call
// timeouts (CallTimeout and ClaimTimeout stay real and long), the deferred minors a4 and a6 (the oracles hold
// the bounds today's design meets; agent_work/questions/2026-12-23-deferred-review-minors.md),
// or more than one node.
package agentprop_test

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/nickstrad/flamethrower/internal/agent"
	"github.com/nickstrad/flamethrower/internal/agent/agenttest"
	"github.com/nickstrad/flamethrower/internal/control"
	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/httpapi"
	"github.com/nickstrad/flamethrower/internal/objstore"
	"github.com/nickstrad/flamethrower/internal/pgstore"
	"github.com/nickstrad/flamethrower/internal/pgstore/pgstoretest"
	"github.com/nickstrad/flamethrower/internal/vmm"
	"github.com/nickstrad/flamethrower/internal/vmm/vmmtest"
)

var (
	_ agent.Clock   = (*agenttest.Clock)(nil)
	_ agent.Clock   = (*agenttest.Scope)(nil)
	_ control.Clock = (*agenttest.Clock)(nil)
	_ vmmtest.Clock = (*agenttest.Scope)(nil)
)

// Timing, in clock time (PLAN.md section 2.4 defaults, drain grace shortened).
const (
	hbEvery    = 2 * time.Second
	sessionTTL = 10 * time.Second
	selfFence  = 8 * time.Second
	drainGrace = 5 * time.Second
	tick       = 250 * time.Millisecond // the agent's self-fence watch period; one clock step
	reaperTick = time.Second
	// maxBackoff is the longest backoff sleep between Complete retries (200 ms << 5).
	maxBackoff = 6400 * time.Millisecond
	// budget is the grant's stage and collect budget (flamed's Limits.StageBudget and
	// CollectBudget, shortened from 120 s so a case can run one out).
	budget = 10 * time.Second

	// What each scenario observes of the VM it acts on, and so how long that VM's guest
	// must have left to run when the scenario begins (prepVM's need). A guest that would
	// end by itself inside the window lets the scenario's region count while its oracle
	// has nothing to bite on (Astra's review of n5-flake, finding 1).
	//
	// fenceLook: the fence scenario holds the stall until this long after the last
	// accepted heartbeat. checkSelfFence reports a VM it finds past SelfFence + 2 ticks at
	// two steps in a row, the second at most SelfFence + 4 ticks after that heartbeat,
	// which is never later than the scenario's start.
	fenceLook = selfFence + 6*tick
	// drainBound: how long after Service.Drain the agent's Run may take to return. An
	// agent that hears of the drain and ignores flamed's deadline waits for its guests, so
	// only a guest that would run past this bound makes it late.
	drainBound = drainGrace + 2*hbEvery + maxBackoff + 2*tick
	// fencedLook: an evicted or superseded agent learns it at its next heartbeat, at
	// most hbEvery after the session ended, and must kill its VMs then (PLAN.md 2.4). The
	// evict and supersede scenarios look at the VM they chose this long after the session
	// ended (two steps of slack, as the other oracles allow) and fail unless it is dead
	// (fencingWatch). Their older checks cannot stand in for that look: they wait for a new
	// session, or for Run to return, for up to hbEvery + 2*maxBackoff + 4 ticks (15.8 s),
	// and in that time a guest ends by itself or the self-fence watch kills it (with the
	// same KilledSelfFence cause as the fencing path), so an agent whose fencing path
	// kills nothing, or kills late, passed them (Astra's confirm review of n5-flake,
	// finding 1). Only the time of the kill tells the three apart.
	fencedLook = hbEvery + 2*tick
	// fencedNeed: how long the chosen VM's guest must have left when the session ends, so
	// that its own end is well after the look.
	fencedNeed = 2 * hbEvery
)

var (
	errStalled = fmt.Errorf("control plane stalled (injected): %w", domain.ErrInfrastructure)
	errDead    = fmt.Errorf("this agent process is dead (in-process crash): %w", domain.ErrInfrastructure)
	errTrFault = fmt.Errorf("transfer fault (injected): %w", domain.ErrInfrastructure)
)

type stallMode int

const (
	stallNone stallMode = iota
	stallHang           // calls hang until the stall is lifted, then fail
	stallFail           // calls fail at once
)

// world is one case: one control plane, one node identity (one state directory) and the
// agent instances that have run on it.
type world struct {
	lateBefore map[string]bool // VMs past the self-fence bound at the previous clock step

	rt       *rapid.T
	ctx      context.Context
	clk      *agenttest.Clock
	pg       *pgstore.Store
	mem      *objstore.Memory
	fault    *objstore.Faulty
	svc      *control.Service
	client   *httpapi.Client
	xfer     *httpapi.Transfer
	stateDir string
	log      *slog.Logger
	stats    *stats

	act      atomic.Uint64 // bumped by every call, transfer and VM start/end
	inflight atomic.Int64  // calls and VMs doing work now (parked and waiting ones excluded)

	mu       sync.Mutex
	stall    stallMode
	stallCh  chan struct{} // closed when the stall is lifted
	trFaults map[string]int
	vms      []*vmRec
	hangs    []*hangRec
	gen      int
	inst     *instance
	jobs     []domain.JobID
	variant  int
	lastReap time.Time
	actions  int
	forcing  bool // a scenario action is running: it does not count against maxActions
	nodeID   domain.NodeID
	// healthySince is when the last injected control-plane fault ended: ensureLive wants
	// an instance that flamed has accepted since then (a session registered before a
	// long stall may have expired without the agent knowing yet).
	healthySince time.Time
}

// hangRec is one transfer held by a drawn hang fault until its context ends (the stage
// or collect budget runs out, or the attempt is stopped) or its instance dies.
type hangRec struct {
	kind  string // hangGet (staging) or hangPut (the collect's outcome.json)
	url   string // the held transfer's URL (an outcome.json key names its attempt)
	in    *instance
	start time.Time
	end   time.Time
	alive bool
	// Set when the hold ends: whether the agent's budget ended it, and what did if not.
	byBudget bool
	cause    error
}

type vmRec struct {
	gen     int
	attempt string
	start   time.Time
	end     time.Time
	alive   bool
	cancel  context.CancelCauseFunc
	// endsBy is when the guest ends if nothing kills it first: its scripted run time, or
	// the run deadline for a guest that hangs. Zero until the guest has read its job.
	endsBy time.Time
}

// instance is one agent process.
type instance struct {
	w     *world
	gen   int
	scope *agenttest.Scope
	node  *agent.Node
	stop  context.CancelFunc
	done  chan struct{}

	armed  atomic.Value // string: the crash point that kills this instance
	dead   atomic.Bool
	diedCh chan struct{} // closed when the instance dies

	// Set before done is closed.
	err      error
	returned bool // Run returned (false: the instance died at a crash point)
	endedAt  time.Time
	crashAt  string

	// Guarded by w.mu.
	session      domain.SessionID
	registered   bool
	lastAccepted time.Time // clock time of the last accepted heartbeat (or register)
}

func (in *instance) finished() bool {
	select {
	case <-in.done:
		return true
	default:
		return false
	}
}

// ---- the agent's ports, wrapped ----

type cpWrap struct {
	in    *instance
	inner *httpapi.Client
}

// gate is passed by every control-plane call before it reaches flamed.
func (c cpWrap) gate(ctx context.Context) error {
	w := c.in.w
	if c.in.dead.Load() {
		return errDead
	}
	w.mu.Lock()
	mode, ch := w.stall, w.stallCh
	w.mu.Unlock()
	switch mode {
	case stallFail:
		w.act.Add(1)
		return errStalled
	case stallHang:
		select {
		case <-ch:
		case <-ctx.Done():
		}
		w.act.Add(1)
		return errStalled
	}
	w.inflight.Add(1)
	w.act.Add(1)
	return nil
}

// done ends a call that passed gate. A dead instance never sees an answer.
func (c cpWrap) done(err error) error {
	c.in.w.inflight.Add(-1)
	c.in.w.act.Add(1)
	if c.in.dead.Load() {
		return errDead
	}
	return err
}

func (c cpWrap) Register(ctx context.Context, req agent.RegisterReq) (agent.RegisterResp, error) {
	if err := c.gate(ctx); err != nil {
		return agent.RegisterResp{}, err
	}
	resp, err := c.inner.Register(ctx, req)
	if err = c.done(err); err == nil {
		w := c.in.w
		w.mu.Lock()
		c.in.session, c.in.registered, c.in.lastAccepted = req.SessionID, true, w.clk.Now()
		w.mu.Unlock()
	}
	return resp, err
}

func (c cpWrap) Heartbeat(ctx context.Context, req agent.HeartbeatReq) (agent.HeartbeatResp, error) {
	sent := c.in.w.clk.Now()
	if err := c.gate(ctx); err != nil {
		return agent.HeartbeatResp{}, err
	}
	resp, err := c.inner.Heartbeat(ctx, req)
	if err = c.done(err); err == nil && resp.Accepted {
		w := c.in.w
		w.mu.Lock()
		if sent.After(c.in.lastAccepted) {
			c.in.lastAccepted = sent
		}
		w.mu.Unlock()
	}
	return resp, err
}

func (c cpWrap) Claim(ctx context.Context, sid domain.SessionID, cid domain.ClaimID, free agent.Capacity) ([]agent.Grant, error) {
	if err := c.gate(ctx); err != nil {
		return nil, err
	}
	g, err := c.inner.Claim(ctx, sid, cid, free)
	return g, c.done(err)
}

func (c cpWrap) Uploads(ctx context.Context, sid domain.SessionID, aid domain.AttemptID, names []string) (map[string]agent.SignedURL, error) {
	if err := c.gate(ctx); err != nil {
		return nil, err
	}
	u, err := c.inner.Uploads(ctx, sid, aid, names)
	return u, c.done(err)
}

func (c cpWrap) Complete(ctx context.Context, sid domain.SessionID, aid domain.AttemptID) (agent.CompleteResp, error) {
	if err := c.gate(ctx); err != nil {
		return agent.CompleteResp{}, err
	}
	r, err := c.inner.Complete(ctx, sid, aid)
	return r, c.done(err)
}

func (c cpWrap) Release(ctx context.Context, sid domain.SessionID, aid domain.AttemptID) error {
	if err := c.gate(ctx); err != nil {
		return err
	}
	return c.done(c.inner.Release(ctx, sid, aid))
}

func (c cpWrap) Deregister(ctx context.Context, sid domain.SessionID) error {
	if err := c.gate(ctx); err != nil {
		return err
	}
	return c.done(c.inner.Deregister(ctx, sid))
}

// trWrap is the real signed-URL transfer with drawn faults: failGet / failPut fail
// before the request; losePut makes the request and then reports a failure (the retry
// then finds the object and gets 412); hangGet holds a staging fetch and hangPut the
// collect's outcome.json upload until the transfer's context ends, so only the agent's
// stage or collect budget (or a stop) ends it.
type trWrap struct{ in *instance }

func (t trWrap) take(kind string) bool {
	w := t.in.w
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.trFaults[kind] > 0 {
		w.trFaults[kind]--
		w.stats.add("fault:transfer-" + kind)
		if !strings.HasPrefix(kind, "hang") {
			w.stats.add("fault:transfer fired")
		}
		return true
	}
	return false
}

// hang holds a transfer until ctx ends or the instance dies. It counts as idle for
// settle, like a parked call. checkBudgets reports one that outlives its budget.
func (t trWrap) hang(ctx context.Context, kind, url string) error {
	w := t.in.w
	w.mu.Lock()
	rec := &hangRec{kind: kind, url: url, in: t.in, start: w.clk.Now(), alive: true}
	w.hangs = append(w.hangs, rec)
	w.mu.Unlock()
	w.act.Add(1)
	select {
	case <-ctx.Done():
	case <-t.in.diedCh:
	}
	byBudget := errors.Is(context.Cause(ctx), context.DeadlineExceeded) && !t.in.dead.Load()
	w.mu.Lock()
	rec.alive, rec.end, rec.byBudget, rec.cause = false, w.clk.Now(), byBudget, context.Cause(ctx)
	w.mu.Unlock()
	w.act.Add(1)
	if byBudget {
		w.stats.add("budget: " + kind + " ended by the budget")
	}
	return fmt.Errorf("transfer held by a hang fault until its context ended: %w (%w)", errTrFault, ctx.Err())
}

func (t trWrap) Get(ctx context.Context, u agent.SignedURL, dst io.Writer, maxBytes int64) (int64, error) {
	w := t.in.w
	if t.in.dead.Load() {
		return 0, errDead
	}
	if t.take("failGet") {
		w.act.Add(1)
		return 0, errTrFault
	}
	if t.take("hangGet") {
		return 0, t.hang(ctx, "hangGet", u.URL)
	}
	w.inflight.Add(1)
	w.act.Add(1)
	defer func() { w.inflight.Add(-1); w.act.Add(1) }()
	return w.xfer.Get(ctx, u, dst, maxBytes)
}

func (t trWrap) Put(ctx context.Context, u agent.SignedURL, r io.Reader, size int64) error {
	w := t.in.w
	if t.in.dead.Load() {
		return errDead
	}
	if t.take("failPut") {
		w.act.Add(1)
		return errTrFault
	}
	// Live log segments are uploaded under a call deadline; only the collect's own
	// outcome.json upload runs under the collect budget alone.
	if strings.Contains(u.URL, "outcome.json") && t.take("hangPut") {
		return t.hang(ctx, "hangPut", u.URL)
	}
	w.inflight.Add(1)
	w.act.Add(1)
	defer func() { w.inflight.Add(-1); w.act.Add(1) }()
	err := w.xfer.Put(ctx, u, r, size)
	if err == nil && t.take("losePut") {
		return errTrFault
	}
	return err
}

func (t trWrap) Head(ctx context.Context, u agent.SignedURL) (int64, error) {
	w := t.in.w
	if t.in.dead.Load() {
		return 0, errDead
	}
	w.inflight.Add(1)
	w.act.Add(1)
	defer func() { w.inflight.Add(-1); w.act.Add(1) }()
	return w.xfer.Head(ctx, u)
}

// runWrap records every VM: which instance ran it, when it started and ended, and when
// its scripted guest would end if nothing killed it. Each VM gets a scripted runner of
// its own, so the script can write to that VM's record.
type runWrap struct{ in *instance }

func (r runWrap) Run(ctx context.Context, spec vmm.Spec) (vmm.Result, error) {
	w := r.in.w
	vctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	rec := &vmRec{gen: r.in.gen, attempt: spec.AttemptID, alive: true, cancel: cancel}
	w.mu.Lock()
	if r.in.dead.Load() {
		w.mu.Unlock()
		return vmm.Result{VMMExit: -1}, errDead
	}
	rec.start = w.clk.Now()
	w.vms = append(w.vms, rec)
	w.mu.Unlock()
	w.inflight.Add(1)
	w.act.Add(1)
	inner := &vmmtest.Runner{Clock: r.in.scope,
		Script: func(job vmmtest.GuestJob, inputs map[string][]byte) vmmtest.Behaviour {
			b := script(job, inputs)
			natural := spec.RunTimeout
			if !b.Hang && b.Run < natural {
				natural = b.Run
			}
			w.mu.Lock()
			rec.endsBy = w.clk.Now().Add(natural)
			w.mu.Unlock()
			return b
		},
		Waiting: func(_ string, waiting bool) {
			if waiting {
				w.inflight.Add(-1)
			} else {
				w.inflight.Add(1)
			}
			w.act.Add(1)
		}}
	res, err := inner.Run(vctx, spec)
	w.mu.Lock()
	rec.alive, rec.end = false, w.clk.Now()
	w.mu.Unlock()
	w.inflight.Add(-1)
	w.act.Add(1)
	return res, err
}

// script turns a job's command into a scripted guest: "prop run=<ms> exit=<code>",
// "prop hang" or "prop crash run=<ms>".
func script(job vmmtest.GuestJob, _ map[string][]byte) vmmtest.Behaviour {
	cmd := job.Command[len(job.Command)-1]
	b := vmmtest.Behaviour{Console: []byte("prop guest\n")}
	for _, f := range strings.Fields(cmd) {
		k, v, _ := strings.Cut(f, "=")
		switch k {
		case "hang":
			b.Hang = true
		case "crash":
			b.Crash = true
		case "run":
			ms, _ := strconv.Atoi(v)
			b.Run = time.Duration(ms) * time.Millisecond
		case "exit":
			c, _ := strconv.Atoi(v)
			b.ExitCode = int32(c)
		}
	}
	if !b.Hang && !b.Crash {
		b.Files = map[string][]byte{"v.txt": []byte(cmd + "\n")}
	}
	return b
}

// ---- instances ----

// start runs a new agent process on the state directory, with a crash point armed if
// armed is not empty.
func (w *world) start(armed string) *instance {
	w.gen++
	in := &instance{w: w, gen: w.gen, scope: w.clk.Scope(), done: make(chan struct{}), diedCh: make(chan struct{})}
	in.armed.Store(armed)
	ctx, stop := context.WithCancel(context.Background())
	in.stop = stop
	cache, err := agent.NewBlobCache(filepath.Join(w.stateDir, "cache"), 64<<20, trWrap{in})
	if err != nil {
		w.rt.Fatalf("NewBlobCache: %v", err)
	}
	cache.UseClock(in.scope)
	cfg := agent.Config{StateDir: w.stateDir, Name: "prop-node", Arch: domain.ArchAMD64,
		Capabilities: []string{domain.CapFirecracker}, FCVersion: "v1.19.0",
		Capacity:  agent.Capacity{VCPUs: 2, MemMiB: 1024, DiskMiB: 4096},
		SelfFence: selfFence, DrainTimeout: time.Minute, CallTimeout: 10 * time.Second, ClaimTimeout: 10 * time.Second,
		Clock: in.scope}
	crash := func(point string) {
		if in.armed.Load().(string) == point {
			in.crashAt = point
			w.stats.add("crash:" + point)
			in.die("crash at " + point)
			runtime.Goexit()
		}
	}
	// The startup sweep kills whatever an earlier instance left running (PLAN.md 2.4).
	sweep := func(context.Context) ([]string, error) {
		w.killVMs(func(v *vmRec) bool { return v.gen < in.gen })
		return nil, nil
	}
	in.node = agent.NewNode(cpWrap{in, w.client}, trWrap{in}, runWrap{in}, cache, cfg, w.log, crash, sweep)
	go func() {
		defer close(in.done)
		defer func() { in.endedAt = w.clk.Now() }()
		err := in.node.Run(ctx)
		in.err, in.returned = err, true
	}()
	w.mu.Lock()
	w.inst = in
	w.mu.Unlock()
	w.stats.add("agent-start")
	return in
}

// die makes the instance dead to the outside world at once, as a crash or kill -9
// would: its calls and transfers fail without reaching anything, its VMs are killed,
// its clock scope runs out (so its goroutines unwind in real time) and Run's context
// ends. The state directory is left as it is.
func (in *instance) die(why string) {
	w := in.w
	w.mu.Lock()
	if in.dead.Load() {
		w.mu.Unlock()
		return
	}
	in.dead.Store(true)
	close(in.diedCh)
	for _, v := range w.vms {
		if v.gen == in.gen && v.alive {
			v.cancel(&vmm.KillError{Cause: vmm.KilledSelfFence})
		}
	}
	w.mu.Unlock()
	in.scope.Kill()
	in.stop()
	w.stats.add("agent-death")
}

// waitGone waits (real time) for a dead instance's goroutines to let go of the state
// directory.
func (w *world) waitGone(in *instance) {
	select {
	case <-in.done:
	case <-time.After(20 * time.Second):
		w.rt.Fatalf("agent instance %d did not unwind within 20 s of real time after it died", in.gen)
	}
}

func (w *world) killVMs(match func(*vmRec) bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, v := range w.vms {
		if v.alive && match(v) {
			v.cancel(&vmm.KillError{Cause: vmm.KilledSelfFence})
		}
	}
}

func (w *world) current() *instance {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.inst
}

// ---- time ----

// settle waits in real time until nothing has happened for a few milliseconds and no
// call, transfer or VM is doing work (a parked call and a guest waiting for its run
// time are idle). Bounded: a busy host only makes the next step start later.
func (w *world) settle() {
	activity := func() uint64 { return w.act.Load() + w.clk.Activity() }
	last, quiet := activity(), 0
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		time.Sleep(time.Millisecond)
		a := activity()
		if a == last && w.inflight.Load() <= 0 {
			if quiet++; quiet >= 8 {
				return
			}
			continue
		}
		last, quiet = a, 0
	}
}

// advance moves the clock d forward in steps of one watch tick, running the reaper
// every second of clock time and checking the per-step oracles after each step.
func (w *world) advance(d time.Duration) {
	for d > 0 {
		step := min(d, tick)
		d -= step
		w.noteFenceRegion(step)
		w.clk.Advance(step)
		if now := w.clk.Now(); now.Sub(w.lastReap) >= reaperTick {
			w.lastReap = now
			_ = w.svc.ReaperTick(w.ctx) // injected store faults may fail a sweep; the next tick repeats it
		}
		w.settle()
		w.checkSelfFence()
		w.checkBudgets()
	}
}

// noteFenceRegion counts the steps that take a running VM of the live instance past
// SelfFence since its last accepted heartbeat: the region where only the self-fence watch
// stands between the VM and checkSelfFence (review a2). The coverage verdict requires it.
func (w *world) noteFenceRegion(step time.Duration) {
	w.mu.Lock()
	defer w.mu.Unlock()
	in := w.inst
	if in == nil || in.dead.Load() || in.finished() || !in.registered {
		return
	}
	if w.clk.Now().Add(step).Sub(in.lastAccepted) <= selfFence {
		return
	}
	for _, v := range w.vms {
		if v.alive && v.gen == in.gen {
			w.stats.add("self-fence: a running VM crossed SelfFence")
			return
		}
	}
}

// eventually polls cond in real time without moving the clock.
func eventually(cond func() bool, real time.Duration) bool {
	for deadline := time.Now().Add(real); ; {
		if cond() {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// ---- per-step oracles ----

// checkSelfFence: no VM runs more than SelfFence (plus two watch ticks: the watch looks
// every tick, and the step that crosses the line is one tick long) past the last
// heartbeat its instance had accepted (PLAN.md section 2.4, self-fencing). Fable review
// a2: before the fix only a heartbeat call that returned could fence.
func (w *world) checkSelfFence() {
	// late maps each VM past the bound to its message.
	late := func() map[string]string {
		w.mu.Lock()
		defer w.mu.Unlock()
		now := w.clk.Now()
		out := map[string]string{}
		for _, v := range w.vms {
			if !v.alive {
				continue
			}
			var in *instance
			if w.inst != nil && w.inst.gen == v.gen {
				in = w.inst
			}
			if in == nil {
				out[v.attempt] = fmt.Sprintf("VM %s of agent instance %d, which is no longer current", v.attempt, v.gen)
				continue
			}
			if since := now.Sub(in.lastAccepted); since > selfFence+2*tick {
				out[v.attempt] = fmt.Sprintf("VM %s of instance %d still running %s after the last accepted heartbeat (SelfFence %s)",
					v.attempt, v.gen, since, selfFence)
			}
		}
		return out
	}
	if len(late()) == 0 || eventually(func() bool { return len(late()) == 0 }, 3*time.Second) {
		w.lateBefore = nil
		return
	}
	// A VM is reported once it is past the bound at two clock steps in a row. The watch
	// kills at its ticks; its "attempts started since" branch kills a VM that started
	// while fenced (a grant staged before a stall) at the next tick, and the real-time
	// wait above does not move the clock, so such a VM is given that one tick.
	now := late()
	var bad []string
	for id, msg := range now {
		if w.lateBefore[id] {
			bad = append(bad, msg)
		}
	}
	if len(bad) > 0 {
		sort.Strings(bad)
		w.rt.Fatalf("self-fence (PLAN.md 2.4, review a2): %s", strings.Join(bad, "; "))
	}
	w.lateBefore = map[string]bool{}
	for id := range now {
		w.lateBefore[id] = true
	}
	w.stats.add("self-fence: a VM started while fenced is given one more watch tick")
}

// checkBudgets: a held transfer of the live instance ends within its budget of clock
// time (plus two steps, as for the self-fence watch): the agent enforces the stage and
// collect budgets with its own timer (PLAN.md section 2.4), so a hang that the budget does
// not end is a budget on some other clock (review finding 2).
func (w *world) checkBudgets() {
	late := func() []string {
		w.mu.Lock()
		defer w.mu.Unlock()
		now := w.clk.Now()
		var out []string
		for _, h := range w.hangs {
			if h.alive && !h.in.dead.Load() && now.Sub(h.start) > budget+2*tick {
				out = append(out, fmt.Sprintf("%s of instance %d held %s of clock time (budget %s)", h.kind, h.in.gen, now.Sub(h.start), budget))
			}
		}
		return out
	}
	if len(late()) == 0 || eventually(func() bool { return len(late()) == 0 }, 3*time.Second) {
		return
	}
	w.rt.Fatalf("stage/collect budget (PLAN.md 2.4, review finding 2): a transfer outlived its budget: %s", strings.Join(late(), "; "))
}

func (w *world) jobViews() []control.JobView {
	var out []control.JobView
	for _, j := range w.jobs {
		v, err := w.svc.GetJob(w.ctx, j)
		if err != nil {
			w.rt.Fatalf("GetJob %s: %v", j, err)
		}
		out = append(out, v)
	}
	return out
}

func live(s domain.AttemptState) bool { return s == domain.AttemptLeased || s == domain.AttemptRunning }

// checkI2: a job has at most one live attempt in Postgres.
func (w *world) checkI2() {
	for _, v := range w.jobViews() {
		n := 0
		for _, a := range v.Attempts {
			if live(a.State) {
				n++
			}
		}
		if n > 1 {
			w.rt.Fatalf("I2: job %s has %d live attempts: %+v", v.Row.JobID, n, v.Attempts)
		}
	}
}

func (w *world) aliveVMs(match func(*vmRec) bool) []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var out []string
	for _, v := range w.vms {
		if v.alive && (match == nil || match(v)) {
			out = append(out, fmt.Sprintf("%s(instance %d)", v.attempt, v.gen))
		}
	}
	return out
}

// checkNoOrphanVMs: no VM of a dead or exited instance runs.
func (w *world) checkNoOrphanVMs() {
	orphan := func(v *vmRec) bool {
		in := w.inst
		return in == nil || v.gen != in.gen || in.dead.Load() || in.finished()
	}
	if len(w.aliveVMs(orphan)) > 0 && !eventually(func() bool { return len(w.aliveVMs(orphan)) == 0 }, 3*time.Second) {
		w.rt.Fatalf("VMs of a dead or exited agent instance still run: %v", w.aliveVMs(orphan))
	}
}

func (w *world) check() {
	w.checkSelfFence()
	w.checkNoOrphanVMs()
	w.checkI2()
}

// ---- liveness helpers ----

// revive starts a new instance if the current one has ended, as systemd would (after a
// heartbeat's pause when it ended with node_busy).
func (w *world) revive() {
	in := w.current()
	if in != nil && in.dead.Load() {
		w.waitGone(in)
	}
	if in != nil && !in.finished() {
		return
	}
	if in != nil && errors.Is(in.err, agent.ErrNodeBusy) {
		if w.clk.Now().Sub(in.endedAt) < hbEvery {
			return
		}
		w.stats.add("register:node_busy")
	}
	w.start("")
}

// ensureLive runs instances until one is registered, failing if that takes more than
// bound of clock time.
func (w *world) ensureLive(bound time.Duration, why string) *instance {
	start := w.clk.Now()
	for {
		w.settle()
		in := w.current()
		if in != nil && !in.dead.Load() {
			// Registering against a healthy flamed takes no clock time at all: wait for
			// it (or for the instance to end) in real time before moving the clock.
			registered := func() bool {
				w.mu.Lock()
				defer w.mu.Unlock()
				return in.registered
			}
			fresh := func() bool {
				w.mu.Lock()
				defer w.mu.Unlock()
				return in.registered && !in.lastAccepted.Before(w.healthySince)
			}
			if !registered() {
				eventually(func() bool { return registered() || in.finished() }, 2*time.Second)
			}
			if fresh() && !in.finished() {
				return in
			}
		}
		if in != nil && in.dead.Load() {
			w.waitGone(in)
		}
		if in == nil || in.finished() {
			w.revive()
			if w.current() != in {
				continue
			}
		}
		if took := w.clk.Now().Sub(start); took > bound {
			var last error
			if in != nil && in.finished() {
				last = in.err
			}
			w.rt.Fatalf("%s: the agent did not register within %s of clock time (took %s; last instance ended with %v)", why, bound, took, last)
		}
		w.advance(tick)
	}
}

func (w *world) liftStall() {
	w.mu.Lock()
	if w.stall != stallNone {
		close(w.stallCh)
		w.stall = stallNone
		w.healthySince = w.clk.Now()
	}
	w.mu.Unlock()
}

// quiet ends every injected fault: stall, transfer faults, store faults, armed crash
// points.
func (w *world) quiet() {
	w.liftStall()
	w.mu.Lock()
	w.trFaults = map[string]int{}
	w.mu.Unlock()
	w.fault.Reset()
	if in := w.current(); in != nil {
		in.armed.Store("")
	}
}

func (w *world) nodeRow() control.NodeRow {
	nodes, err := w.svc.ListNodes(w.ctx)
	if err != nil {
		w.rt.Fatalf("ListNodes: %v", err)
	}
	for _, n := range nodes {
		if n.NodeID == w.nodeID {
			return n
		}
	}
	w.rt.Fatalf("node %s not listed", w.nodeID)
	return control.NodeRow{}
}

func (w *world) liveAttemptsOnNode() []string {
	var out []string
	for _, v := range w.jobViews() {
		for _, a := range v.Attempts {
			if live(a.State) && a.NodeID == w.nodeID {
				out = append(out, a.AttemptID.String())
			}
		}
	}
	return out
}

// ---- actions ----

func (w *world) budget() bool {
	if w.forcing {
		return true
	}
	w.actions++
	return w.actions <= maxActions
}

// maxActions caps the actions a case runs (rapid's Repeat draws about 30): each one
// moves real goroutines through clock steps, which costs real time. Steps past the cap
// do nothing.
const maxActions = 14

func (w *world) submit(rt *rapid.T) {
	if !w.budget() {
		return
	}
	kind := rapid.SampledFrom([]string{"ok", "ok", "fail", "hang", "crash"}).Draw(rt, "job-kind")
	// Up to 20 s of run time, so a VM can outlive the self-fence window (8 s) of a stall.
	runMS := rapid.IntRange(1, 80).Draw(rt, "job-run-quarters") * 250
	w.submitJob(kind, runMS, "v1")
}

// submitJob submits one job of the given kind on alpine:<tag>.
func (w *world) submitJob(kind string, runMS int, tag string) domain.JobID {
	rt := w.rt
	w.variant++
	cmd := fmt.Sprintf("prop v=%d run=%d", w.variant, runMS)
	timeout := 30
	switch kind {
	case "fail":
		cmd += " exit=3"
	case "hang":
		cmd, timeout = fmt.Sprintf("prop v=%d hang", w.variant), 25
	case "crash":
		cmd += " crash"
	}
	req := domain.JobRequest{Image: domain.ImageName{Name: "alpine", Tag: tag}, Command: []string{"/bin/sh", "-c", cmd},
		TimeoutS: timeout, MaxAttempts: 3}
	id := domain.NewJobID()
	// Submit is idempotent by job ID: the client repeats it past injected store faults.
	var err error
	for try := 0; try < 5; try++ {
		if _, err = w.svc.Submit(w.ctx, id, req); err == nil || !errors.Is(err, domain.ErrInfrastructure) {
			break
		}
	}
	if err != nil {
		rt.Fatalf("Submit: %v", err)
	}
	w.jobs = append(w.jobs, id)
	w.stats.add("submit:" + kind)
	w.revive()
	w.settle()
	return id
}

func (w *world) advanceAction(rt *rapid.T) {
	if !w.budget() {
		return
	}
	w.revive()
	w.advance(time.Duration(rapid.IntRange(1, 32).Draw(rt, "advance-quarters")) * tick)
}

// stall makes the control plane hang or fail every call for a while; past the session
// TTL the reaper expires the session and the agent must be fenced and register again.
func (w *world) stallAction(rt *rapid.T) {
	if !w.budget() {
		return
	}
	mode := rapid.SampledFrom([]stallMode{stallHang, stallFail}).Draw(rt, "stall-mode")
	d := time.Duration(rapid.IntRange(4, 60).Draw(rt, "stall-quarters")) * tick
	w.revive()
	w.mu.Lock()
	if w.stall == stallNone {
		w.stallCh = make(chan struct{})
	}
	w.stall = mode
	w.mu.Unlock()
	w.stats.add(fmt.Sprintf("stall:%s", map[stallMode]string{stallHang: "hang", stallFail: "fail"}[mode]))
	if d > sessionTTL {
		w.stats.add("stall:past-session-ttl")
	}
	if d > selfFence {
		w.stats.add("stall:past-self-fence")
	}
	w.advance(d)
	w.liftStall()
	w.settle()
}

func (w *world) transferFault(rt *rapid.T) {
	if !w.budget() {
		return
	}
	kind := rapid.SampledFrom([]string{"failGet", "failPut", "losePut", "hangGet", "hangPut"}).Draw(rt, "transfer-fault")
	n := rapid.IntRange(1, 3).Draw(rt, "transfer-fault-n")
	w.mu.Lock()
	w.trFaults[kind] += n
	w.mu.Unlock()
}

func (w *world) storeFault(rt *rapid.T) {
	if !w.budget() {
		return
	}
	op := rapid.SampledFrom([]objstore.Op{objstore.OpGet, objstore.OpHead, objstore.OpCreateIfAbsent,
		objstore.OpPresignPut, objstore.OpPresignGet}).Draw(rt, "store-op")
	n := rapid.IntRange(1, 2).Draw(rt, "store-fault-n")
	if rapid.Bool().Draw(rt, "store-lose") {
		w.fault.LoseResponses(op, objstore.AnyKey, n)
		w.stats.add("fault:store-lose-" + string(op))
	} else {
		w.fault.FailNext(op, objstore.AnyKey, n)
		w.stats.add("fault:store-fail-" + string(op))
	}
}

// drain is `flame node drain`: Service.Drain, then nothing but time. Finding 3: the
// agent must stop by itself, Run must return nil, the node must be LEFT and hold no
// live attempt.
func (w *world) drain(rt *rapid.T) {
	if !w.budget() {
		return
	}
	w.quiet()
	in := w.ensureLive(sessionTTL+3*hbEvery+2*maxBackoff, "before drain")
	if err := w.svc.Drain(w.ctx, w.nodeID); err != nil {
		rt.Fatalf("Drain: %v", err)
	}
	w.stats.add("drain")
	held := len(w.aliveVMs(nil))
	// The agent hears of the drain within a heartbeat, kills what still runs at the
	// deadline flamed set, Releases it and Deregisters. A Complete retry in its backoff
	// sleep can hold the drain one backoff past the deadline: review minor a4, deferred
	// (agent_work/questions/2026-12-23-deferred-review-minors.md), so the bound allows it.
	bound := drainBound
	start := w.clk.Now()
	for !in.finished() && w.clk.Now().Sub(start) <= bound {
		w.advance(tick)
	}
	if !in.finished() && !eventually(in.finished, 5*time.Second) {
		rt.Fatalf("drain (finding 3): Run had not returned %s of clock time after Service.Drain (bound %s)", w.clk.Now().Sub(start), bound)
	}
	if !in.returned || in.err != nil {
		rt.Fatalf("drain (finding 3): Run ended with returned=%v err=%v; want nil (exit 0)", in.returned, in.err)
	}
	if st := w.nodeRow().State; st != control.NodeLeft {
		rt.Fatalf("drain (finding 3): node is %s after the agent finished; want LEFT", st)
	}
	if l := w.liveAttemptsOnNode(); len(l) > 0 {
		rt.Fatalf("drain: the node left holding live attempts %v", l)
	}
	if v := w.aliveVMs(nil); len(v) > 0 {
		rt.Fatalf("drain: VMs still run after the agent exited: %v", v)
	}
	if held > 0 {
		w.stats.add("drain:with-running-vms")
	}
	// The operator starts the agent again: a LEFT node registers anew at once.
	w.start("")
	w.ensureLive(2*hbEvery, "restart after drain")
}

// evict is the operator's override: the session ends, the agent is fenced on its next
// heartbeat, kills its VMs and registers a new session without exiting.
func (w *world) evict(rt *rapid.T) { w.evictVM(rt, nil) }

// evictVM is evict; the scenario passes the VM prepVM chose, and the case fails unless
// the heartbeat that fenced the agent killed it (fencingWatch).
func (w *world) evictVM(rt *rapid.T, chosen *vmRec) {
	if !w.budget() {
		return
	}
	w.quiet()
	in := w.ensureLive(sessionTTL+3*hbEvery+2*maxBackoff, "before evict")
	w.mu.Lock()
	before := in.session
	w.mu.Unlock()
	vms := w.aliveVMs(func(v *vmRec) bool { return v.gen == in.gen })
	if err := w.svc.Evict(w.ctx, w.nodeID); err != nil {
		rt.Fatalf("Evict: %v", err)
	}
	w.stats.add("evict")
	fw := w.watchFencing("evict", in, chosen)
	// Fenced on the next beat; the re-register waits for the killed attempts to report
	// (their Complete or stop), which a backoff can delay.
	bound := hbEvery + 2*maxBackoff + 4*tick
	start := w.clk.Now()
	renewed := func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return in.session != before
	}
	for !renewed() && !in.finished() && w.clk.Now().Sub(start) <= bound {
		w.advance(tick)
		fw.step()
	}
	fw.finish()
	if !renewed() && !eventually(renewed, 5*time.Second) {
		rt.Fatalf("evict: the agent had no new session %s of clock time after its session was ended (finished=%v err=%v)",
			w.clk.Now().Sub(start), in.finished(), in.err)
	}
	if in.finished() {
		rt.Fatalf("evict: the agent exited (%v); an expired session must register anew, not exit", in.err)
	}
	for _, id := range vms {
		for _, a := range w.aliveVMs(nil) {
			if a == id {
				rt.Fatalf("evict: VM %s that ran under the ended session still runs", id)
			}
		}
	}
	if len(vms) > 0 {
		w.stats.add("evict:with-running-vms")
	}
}

// supersede: another process takes over this node ID with the agent's own session as
// supersedes. The agent must kill its VMs and exit with ErrSuperseded; the operator
// then evicts the impostor, or its session expires, and the agent starts again.
func (w *world) supersede(rt *rapid.T) { w.supersedeVM(rt, nil) }

// supersedeVM is supersede; the scenario passes the VM prepVM chose, and the case fails
// unless the heartbeat that fenced the agent killed it (fencingWatch).
func (w *world) supersedeVM(rt *rapid.T, chosen *vmRec) {
	if !w.budget() {
		return
	}
	w.quiet()
	in := w.ensureLive(sessionTTL+3*hbEvery+2*maxBackoff, "before supersede")
	w.mu.Lock()
	sid := in.session
	w.mu.Unlock()
	held := len(w.aliveVMs(func(v *vmRec) bool { return v.gen == in.gen }))
	impostor := domain.NewSessionID()
	_, err := w.svc.Register(w.ctx, control.RegisterInput{NodeID: w.nodeID, SessionID: impostor, Name: "prop-node",
		Arch: domain.ArchAMD64, Capabilities: []string{domain.CapFirecracker}, FCVersion: "v1.19.0",
		Capacity: control.Capacity{VCPUs: 2, MemMiB: 1024, DiskMiB: 4096}, Supersedes: &sid})
	if err != nil {
		rt.Fatalf("impostor Register: %v", err)
	}
	w.stats.add("supersede")
	fw := w.watchFencing("supersede", in, chosen)
	bound := hbEvery + 2*maxBackoff + 4*tick
	start := w.clk.Now()
	for !in.finished() && w.clk.Now().Sub(start) <= bound {
		w.advance(tick)
		fw.step()
	}
	fw.finish()
	if !in.finished() && !eventually(in.finished, 5*time.Second) {
		rt.Fatalf("superseded: Run had not returned %s of clock time after the takeover", w.clk.Now().Sub(start))
	}
	if !in.returned || !errors.Is(in.err, agent.ErrSuperseded) {
		rt.Fatalf("superseded: Run ended with returned=%v err=%v; want ErrSuperseded", in.returned, in.err)
	}
	if v := w.aliveVMs(func(v *vmRec) bool { return v.gen == in.gen }); len(v) > 0 {
		rt.Fatalf("superseded: VMs still run after Run returned: %v", v)
	}
	if held > 0 {
		w.stats.add("supersede:with-running-vms")
	}
	if rapid.Bool().Draw(rt, "evict-impostor") {
		if err := w.svc.Evict(w.ctx, w.nodeID); err != nil {
			rt.Fatalf("Evict impostor: %v", err)
		}
		w.start("")
		w.ensureLive(2*hbEvery, "restart after evicting the impostor")
	} else {
		// The impostor never beats: the reaper ends its session after the TTL.
		w.advance(sessionTTL + reaperTick + tick)
		w.start("")
		w.ensureLive(2*hbEvery, "restart after the impostor's session expired")
	}
}

// restart is kill -9 and a fresh start: the session file names the live session, so the
// new instance supersedes it at once.
func (w *world) restart(rt *rapid.T) {
	if !w.budget() {
		return
	}
	w.liftStall()
	in := w.ensureLive(sessionTTL+3*hbEvery+2*maxBackoff, "before restart")
	if len(w.aliveVMs(func(v *vmRec) bool { return v.gen == in.gen })) > 0 {
		w.stats.add("restart:with-running-vms")
	}
	in.die("kill -9")
	w.waitGone(in)
	w.stats.add("restart")
	w.start("")
	w.ensureLive(tick, "restart after kill -9")
}

// crashRegister crashes a starting agent at one of the register crash points, then
// starts it again. The session file is written before Register and names the new
// session and the one live before it (PLAN.md section 13.1). After
// agent.after_session_file flamed still holds the previous session and the next start
// supersedes it; after agent.after_register flamed holds the new one and the next start
// supersedes that. Either way it registers at once: no node_busy until the session TTL
// (review minor a6, fixed by chunk n5-agent).
func (w *world) crashRegister(rt *rapid.T) {
	if !w.budget() {
		return
	}
	w.crashRegisterAt(rt, rapid.SampledFrom([]string{"agent.after_register", "agent.after_session_file"}).Draw(rt, "register-crash"))
}

func (w *world) crashRegisterAt(rt *rapid.T, point string) {
	w.liftStall()
	if in := w.ensureLive(sessionTTL+3*hbEvery+2*maxBackoff, "before crash at register"); in != nil {
		in.die("kill -9")
		w.waitGone(in)
	}
	in := w.start(point)
	if !eventually(in.finished, 10*time.Second) {
		rt.Fatalf("crash at %s: the starting agent never reached it", point)
	}
	if in.crashAt != point {
		rt.Fatalf("crash at %s: the instance ended otherwise (returned=%v err=%v)", point, in.returned, in.err)
	}
	w.ensureLive(tick, "registration after a crash at "+point)
}

// crashRun arms one of the attempt crash points; the next attempt to reach it kills the
// instance, and the next action starts a new one.
func (w *world) crashRun(rt *rapid.T) {
	if !w.budget() {
		return
	}
	point := rapid.SampledFrom([]string{"agent.before_upload", "agent.before_outcome", "agent.before_complete"}).Draw(rt, "run-crash")
	w.revive()
	if in := w.current(); in != nil {
		in.armed.Store(point)
	}
	w.stats.add("arm:" + point)
}

// repair: faults stop and the agent is up; within a bound every job is terminal with a
// result, no attempt is live and no VM runs.
func (w *world) repair() {
	w.quiet()
	w.ensureLive(sessionTTL+3*hbEvery+2*maxBackoff, "repair")
	terminal := func() bool {
		for _, v := range w.jobViews() {
			if !v.Row.State.Terminal() {
				return false
			}
		}
		return true
	}
	start := w.clk.Now()
	// Four minutes, or longer when the jobs still queued can hold the node longer than
	// that (queueBound): the bound is on the agent making progress, not on how much work
	// the case left behind.
	bound := max(4*time.Minute, w.queueBound())
	for !terminal() {
		if w.clk.Now().Sub(start) > bound {
			var states []string
			for _, v := range w.jobViews() {
				states = append(states, fmt.Sprintf("%s=%s", v.Row.JobID, v.Row.State))
			}
			w.rt.Fatalf("repair: jobs not terminal %s after faults stopped: %v", bound, states)
		}
		w.advance(4 * tick)
		w.revive()
	}
	w.advance(2 * hbEvery)
	for _, v := range w.jobViews() {
		if v.Result == nil {
			w.rt.Fatalf("repair: terminal job %s (%s) has no result", v.Row.JobID, v.Row.State)
		}
		w.stats.add("job:" + string(v.Row.State))
		for _, a := range v.Attempts {
			if a.Reason != "" {
				w.stats.add("attempt reason " + a.Reason)
			}
			if live(a.State) {
				w.rt.Fatalf("repair: attempt %s of terminal job %s is still %s", a.AttemptID, v.Row.JobID, a.State)
			}
		}
	}
	if v := w.aliveVMs(nil); len(v) > 0 {
		w.rt.Fatalf("repair: VMs still run with every job terminal: %v", v)
	}
	w.check()
}

// ---- scenario actions ----
//
// Each runs whatever it takes to reach one region the coverage verdict requires, without
// counting against maxActions, so the default budget reaches every region in every run
// rather than about half the time (Fable's review of the strengthening build, finding 1).

// force runs one scenario action outside the action cap.
func (w *world) force(f func()) {
	w.forcing = true
	defer func() { w.forcing = false }()
	f()
}

// await advances the clock a step at a time until cond holds, and fails the case if
// that takes more than bound of clock time or the instance ends first. Before failing it
// waits once more in real time without moving the clock, so a slow host cannot fail it.
func (w *world) await(what string, in *instance, bound time.Duration, cond func() bool) {
	start := w.clk.Now()
	for !cond() {
		if took := w.clk.Now().Sub(start); took > bound || in.finished() {
			if eventually(cond, 5*time.Second) {
				return
			}
			w.rt.Fatalf("%s: not within %s of clock time (bound %s; the agent instance: finished=%v dead=%v err=%v)\n%s",
				what, took, bound, in.finished(), in.dead.Load(), in.err, w.describeJobs())
		}
		w.advance(tick)
	}
}

// queueBound is how long the work flamed holds now can keep a newly submitted job
// waiting for the node, with the control plane healthy. Claim grants in submission order
// and the node runs two attempts at a time, so a scenario's job starts only after the
// jobs before it; each of those can hold a slot for its stage budget, run timeout and
// collect budget, once per attempt it may still be charged (a hang job runs to its 25 s
// run timeout three times). It is a deadline for a stuck harness, not a promise of the
// agent's: the scenarios that waited a fixed 90 s for their job failed whenever the queue
// was deeper than that (seed 13808450454844790303, pinned by `make test-seeds`).
func (w *world) queueBound() time.Duration {
	d := 30 * time.Second
	for _, v := range w.jobViews() {
		if v.Row.State.Terminal() {
			continue
		}
		left := max(v.Row.MaxAttempts-v.Row.Charged, 1)
		d += time.Duration(left) * (2*budget + time.Duration(v.Row.TimeoutS)*time.Second)
	}
	return d
}

// describeJobs lists every job and attempt, for a failure message.
func (w *world) describeJobs() string {
	var b strings.Builder
	fmt.Fprintf(&b, "clock %s; jobs:\n", w.clk.Now().Format("15:04:05.00"))
	for _, v := range w.jobViews() {
		fmt.Fprintf(&b, "  job %s %s charged=%d/%d accepted=%s\n", v.Row.JobID, v.Row.State, v.Row.Charged, v.Row.MaxAttempts,
			v.Row.AcceptedAt.Format("15:04:05.00"))
		for _, a := range v.Attempts {
			fmt.Fprintf(&b, "    attempt %s %s reason=%q granted=%s\n", a.AttemptID, a.State, a.Reason, a.GrantedAt.Format("15:04:05.00"))
		}
	}
	return b.String()
}

// prepVM ends every fault, makes sure the agent is registered and holds a VM that will
// still be running need of clock time from now unless something kills it, and returns
// that VM. A VM already running counts only if its guest has that long left (a hang job's
// guest runs to its 25 s run timeout); otherwise prepVM submits a hang job of its own and
// waits for such a VM. So the scenario that follows always acts on a VM that outlasts it:
// before, any running VM was accepted, and a short job's VM could end before the scenario
// reached its region (Fable's confirm review of the strengthening build). need is what
// the scenario's oracle observes plus a margin (the constants fenceLook, drainBound and
// fencedNeed say what that is for each): a guest that ends by itself before the oracle's
// last look is not one the oracle can report.
func (w *world) prepVM(why string, need time.Duration) *vmRec {
	w.quiet()
	in := w.ensureLive(sessionTTL+3*hbEvery+2*maxBackoff, why)
	var got *vmRec
	carried := func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		now := w.clk.Now()
		for _, v := range w.vms {
			if v.alive && v.gen == in.gen && !v.endsBy.IsZero() && v.endsBy.Sub(now) >= need {
				got = v
				return true
			}
		}
		return false
	}
	if carried() {
		w.stats.add("prepVM: a running VM with long enough left")
		return got
	}
	w.submitJob("hang", 0, "v1")
	w.stats.add("prepVM: its own hang job")
	w.await(why+": no VM with "+need.String()+" left to run was started", in, w.queueBound(), carried)
	return got
}

// fencingWatch is the evict and supersede scenarios' evidence that the agent's fencing
// path killed the VM the scenario chose. The session has just been ended; the agent hears
// of it at its next heartbeat, at most hbEvery later, and must kill its VMs then. Three
// things end a VM here, and the last two with the same KilledSelfFence cause: its guest's
// own end, the self-fence watch (SelfFence after the last accepted heartbeat) and the
// fencing path. So the watch does not read the cause. It looks at the VM fencedLook after
// the session ended, a moment the VM's guest would outlive (fencedNeed) and at which the
// self-fence watch is not yet due, and fails the case unless the VM is dead: only the
// fencing path can have ended it by then. A fencing path that kills nothing and waits for
// the guests, or answers late, leaves it running at the look.
type fencingWatch struct {
	w      *world
	what   string
	in     *instance
	vm     *vmRec
	ended  time.Time // when the session was ended
	last   time.Time // the last heartbeat the instance had accepted by then
	endsBy time.Time // the guest's own end
	looked bool
}

// watchFencing starts the watch on vm, at the moment in's session was ended (the clock
// has not moved since). It fails the case if vm cannot give the evidence: it must be
// running, with its guest's own end after the look, and the self-fence watch must not be
// due by the look. nil vm (the random action, which chose no VM): nil, and no look.
func (w *world) watchFencing(what string, in *instance, vm *vmRec) *fencingWatch {
	if vm == nil {
		return nil
	}
	w.mu.Lock()
	f := &fencingWatch{w: w, what: what, in: in, vm: vm, ended: w.clk.Now(), last: in.lastAccepted, endsBy: vm.endsBy}
	alive, gen := vm.alive, vm.gen
	w.mu.Unlock()
	look := f.ended.Add(fencedLook)
	if !alive || gen != in.gen || !f.endsBy.After(look) || look.Sub(f.last) > selfFence {
		w.rt.Fatalf("%s scenario: the VM it chose cannot show a fencing kill: running=%v, of instance %d (the fenced one is %d), its guest's own end is %s after the session ended and the last accepted heartbeat %s before (the look is %s after; SelfFence %s)",
			what, alive, gen, in.gen, f.endsBy.Sub(f.ended), f.ended.Sub(f.last), fencedLook, selfFence)
	}
	return f
}

// step is called after every clock step of the scenario's wait: at fencedLook after the
// session ended it looks.
func (f *fencingWatch) step() {
	if f != nil && !f.looked && f.w.clk.Now().Sub(f.ended) >= fencedLook {
		f.look()
	}
}

// finish is called when the scenario's wait is over. If that was before fencedLook (the
// agent already holds a new session, or Run returned), the VM must be dead already.
func (f *fencingWatch) finish() {
	if f != nil && !f.looked {
		f.look()
	}
}

func (f *fencingWatch) look() {
	w := f.w
	f.looked = true
	dead := func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return !f.vm.alive
	}
	now := w.clk.Now()
	// In real time first, without moving the clock: a slow host must not fail it.
	if !dead() && !eventually(dead, 5*time.Second) {
		w.rt.Fatalf("%s (PLAN.md 2.4): VM %s ran under the session that was ended and still runs %s of clock time later; the heartbeat that fenced the agent (due within %s) did not kill it. Its guest's own end is %s away and the self-fence watch is due %s after the last accepted heartbeat, %s from now: a kill by either is not the fencing path's (the agent instance: finished=%v)",
			f.what, f.vm.attempt, now.Sub(f.ended), hbEvery, f.endsBy.Sub(now), selfFence, f.last.Add(selfFence).Sub(now), f.in.finished())
	}
	w.mu.Lock()
	end := f.vm.end
	w.mu.Unlock()
	if end.Sub(f.ended) > fencedLook || !end.Before(f.endsBy) || end.Sub(f.last) > selfFence {
		w.rt.Fatalf("%s (PLAN.md 2.4): VM %s ended %s after its session was ended (the look is at %s), %s before its guest's own end and %s after the last accepted heartbeat (SelfFence %s): that is not a kill by the fencing heartbeat",
			f.what, f.vm.attempt, end.Sub(f.ended), fencedLook, f.endsBy.Sub(end), end.Sub(f.last), selfFence)
	}
	w.rt.Logf("%s: the chosen VM %s was killed %s after its session was ended, %s before its guest's own end and %s after the last accepted heartbeat",
		f.what, f.vm.attempt, end.Sub(f.ended), f.endsBy.Sub(end), end.Sub(f.last))
	w.stats.add(f.what + ": the chosen VM was killed by the fencing heartbeat")
}

// fenceScenario: a VM runs, then the control plane hangs every call until well past
// SelfFence since the last accepted heartbeat. The watch must kill the VM (review a2);
// checkSelfFence reports it if it does not. The VM is one whose guest would run past the
// end of the stall (fenceLook, and a step), so nothing but the watch ends it while
// checkSelfFence looks: a guest with less left could end by itself between the step that
// counts the region and the second look the oracle needs, and the case would pass with
// the watch disabled (Astra's review of n5-flake, finding 1; the witness is
// TestScenarioGuestOutlastsTheOracle). The scenario fails if it did not carry that
// VM across SelfFence, or if the VM was not killed there: every case reaches the region,
// not only every run, and reaches it with the oracle able to bite.
func (w *world) fenceScenario() {
	const region = "self-fence: a running VM crossed SelfFence"
	vm := w.prepVM("fence scenario", fenceLook+tick)
	in := w.current()
	crossed := w.stats.get(region)
	w.mu.Lock()
	if w.stall == stallNone {
		w.stallCh = make(chan struct{})
	}
	w.stall = stallHang
	w.mu.Unlock()
	w.stats.add("stall:hang")
	w.stats.add("stall:past-self-fence")
	for {
		w.mu.Lock()
		since := w.clk.Now().Sub(in.lastAccepted)
		w.mu.Unlock()
		if since > fenceLook || in.finished() {
			break
		}
		w.advance(tick)
	}
	w.mu.Lock()
	last, alive, end, endsBy := in.lastAccepted, vm.alive, vm.end, vm.endsBy
	w.mu.Unlock()
	w.liftStall()
	w.settle()
	if w.stats.get(region) == crossed {
		w.rt.Fatalf("fence scenario: no running VM was carried past SelfFence (the agent instance: finished=%v err=%v)\n%s",
			in.finished(), in.err, w.describeJobs())
	}
	// The VM prepVM chose ran past SelfFence and was killed before its guest's own end.
	// (Had it still been running, checkSelfFence has failed the case already.)
	if alive || end.Sub(last) <= selfFence || !end.Before(endsBy) {
		w.rt.Fatalf("fence scenario: VM %s was not ended by the self-fence watch: alive=%v, ended %s after the last accepted heartbeat (SelfFence %s), %s before its guest's own end (the agent instance: finished=%v err=%v)\n%s",
			vm.attempt, alive, end.Sub(last), selfFence, endsBy.Sub(end), in.finished(), in.err, w.describeJobs())
	}
	w.stats.add("fence scenario: the chosen VM was killed past SelfFence")
}

// crashRunAt arms an attempt crash point and runs a short job until an attempt reaches
// it and the instance dies there.
func (w *world) crashRunAt(point string) {
	w.quiet()
	in := w.ensureLive(sessionTTL+3*hbEvery+2*maxBackoff, "before a crash at "+point)
	in.armed.Store(point)
	w.stats.add("arm:" + point)
	w.submitJob("ok", 250, "v1")
	// Jobs submitted earlier are granted first (queueBound).
	w.await("crash at "+point+": no attempt reached it", in, w.queueBound(), in.dead.Load)
	w.waitGone(in)
	if in.crashAt != point {
		w.rt.Fatalf("crash at %s: the instance died otherwise (%q)", point, in.crashAt)
	}
}

// budgetScenario holds the next staging fetch (hangGet, on an image the cache has never
// fetched) or the next outcome.json upload (hangPut) until the agent's budget ends it,
// then checks the transfer ended at the budget, by the budget (checkBudgets watches
// every step on the way), and waits for what the timeout must leave at flamed: the
// attempt recorded stage_timeout (its outcome, through Complete), or
// stopped:collect_timeout (a stop report, which the agent sends in its next heartbeat).
// Returning when the hold ended was too early for the second: the report was still
// queued in the agent, and an evict, takeover or crash as the next action ended the
// session first, so flamed recorded the attempt under that reason and a run could end
// without ever recording a collect timeout (the 14/15 coverage flake).
func (w *world) budgetScenario(kind string) {
	w.quiet()
	in := w.ensureLive(sessionTTL+3*hbEvery+2*maxBackoff, "before a "+kind)
	tag := "v1"
	if kind == "hangGet" {
		w.variant++
		tag = fmt.Sprintf("s%d", w.variant)
		putImage(w.rt, w.ctx, w.svc, w.mem, tag)
	}
	// The attempts flamed already holds as stage_timeout: the scenario waits for a new one.
	staged := map[domain.AttemptID]bool{}
	for _, v := range w.jobViews() {
		for _, a := range v.Attempts {
			if a.Reason == domain.ReasonStageTimeout {
				staged[a.AttemptID] = true
			}
		}
	}
	w.mu.Lock()
	w.trFaults[kind] = 1
	n := len(w.hangs)
	w.mu.Unlock()
	w.submitJob("ok", 250, tag)
	held := func() *hangRec {
		w.mu.Lock()
		defer w.mu.Unlock()
		if len(w.hangs) > n {
			return w.hangs[n]
		}
		return nil
	}
	// The hold is taken when the job's turn comes: jobs submitted earlier are granted
	// first (queueBound). From then on the budget is the bound.
	w.await(kind+": no transfer was held", in, w.queueBound(), func() bool { return held() != nil })
	h := held()
	w.await(kind+": the held transfer did not end", in, budget+4*tick, func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return !h.alive
	})
	w.mu.Lock()
	took, byBudget, cause := h.end.Sub(h.start), h.byBudget, h.cause
	w.mu.Unlock()
	if h.in != in || in.dead.Load() {
		w.rt.Fatalf("%s: the agent instance changed or died while the scenario held its transfer (held by instance %d, now %d, dead=%v)",
			kind, h.in.gen, in.gen, in.dead.Load())
	}
	if took > budget+2*tick {
		w.rt.Fatalf("%s: held %s of clock time, past the %s budget", kind, took, budget)
	}
	if !byBudget {
		w.rt.Fatalf("%s: the hold ended after %s of clock time by %v, not by the agent's %s budget (control plane healthy, no fault drawn)\n%s",
			kind, took, cause, budget, w.describeJobs())
	}
	// What flamed must now record, on which attempt, and how long the agent may take.
	// The held fetch is the first one after the fault was set, of whichever attempt needs
	// a blob the cache lacks: the scenario's job on its fresh image, or, in a case that has
	// staged nothing yet, an earlier job on alpine:v1 (and every attempt waiting on that
	// one fetch times out with it). So: an attempt that was not stage_timeout before. The
	// outcome upload and Complete take no clock time.
	want, bound := domain.ReasonStageTimeout, 2*tick
	mine := func(a control.AttemptRow) bool { return !staged[a.AttemptID] }
	if kind == "hangPut" {
		// A stop report rides the next heartbeat (PLAN.md section 2.4). The held upload
		// is the first outcome.json after the fault was set; its URL names its attempt.
		want, bound = "stopped:"+domain.ReasonCollectTimeout, hbEvery+2*tick
		mine = func(a control.AttemptRow) bool { return strings.Contains(h.url, a.AttemptID.String()) }
	}
	w.await(fmt.Sprintf("%s: flamed has not recorded the attempt as %s after the budget ended its transfer", kind, want), in, bound, func() bool {
		for _, v := range w.jobViews() {
			for _, a := range v.Attempts {
				if mine(a) && a.Reason == want {
					return true
				}
			}
		}
		return false
	})
	w.stats.add("budget: " + kind + " recorded at flamed before the scenario returned")
}

// transferScenario makes the next upload fail before its request and runs a job until
// the fault has fired.
func (w *world) transferScenario() {
	w.quiet()
	in := w.ensureLive(sessionTTL+3*hbEvery+2*maxBackoff, "before a transfer fault")
	w.mu.Lock()
	w.trFaults["failPut"] = 1
	w.mu.Unlock()
	w.submitJob("ok", 250, "v1")
	// Jobs submitted earlier are granted first (queueBound).
	w.await("transfer fault: no upload was made", in, w.queueBound(), func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.trFaults["failPut"] == 0
	})
}

// scenarios maps each scenario action to what it runs.
func (w *world) scenarios(rt *rapid.T) map[string]func() {
	return map[string]func(){
		"fence": w.fenceScenario,
		// Drain acts on a VM whose guest would run past the drain bound, so only the agent's
		// kill can end it in time. Evict and supersede hand the VM they chose to the action,
		// which fails the case unless the fencing heartbeat killed it (fencingWatch).
		"drain":                       func() { w.prepVM("before drain", drainBound+2*tick); w.drain(rt) },
		"evict":                       func() { w.evictVM(rt, w.prepVM("before evict", fencedNeed)) },
		"supersede":                   func() { w.supersedeVM(rt, w.prepVM("before supersede", fencedNeed)) },
		"restart":                     func() { w.prepVM("before restart", tick); w.restart(rt) },
		"crash:agent.before_upload":   func() { w.crashRunAt("agent.before_upload") },
		"crash:agent.before_outcome":  func() { w.crashRunAt("agent.before_outcome") },
		"crash:agent.before_complete": func() { w.crashRunAt("agent.before_complete") },
		"crash:agent.after_register": func() {
			w.crashRegisterAt(rt, "agent.after_register")
		},
		"crash:agent.after_session_file": func() {
			w.crashRegisterAt(rt, "agent.after_session_file")
		},
		"stage-timeout":   func() { w.budgetScenario("hangGet") },
		"collect-timeout": func() { w.budgetScenario("hangPut") },
		"transfer":        w.transferScenario,
	}
}

// groups splits the scenario actions over the property's subtests, so each case runs a
// few of them and each run reaches all of them. The fence scenario is in every group: it
// is the one region the random actions reach least.
var groups = []struct {
	name      string
	scenarios []string
}{
	{"drain", []string{"fence", "drain", "crash:agent.before_upload", "stage-timeout", "crash:agent.after_register"}},
	{"evict", []string{"fence", "evict", "crash:agent.before_outcome", "collect-timeout", "crash:agent.after_session_file"}},
	{"supersede", []string{"fence", "supersede", "restart", "crash:agent.before_complete", "transfer"}},
}

// ---- the property ----

// TestAgentAgainstControlPlane pins PLAN.md section 2.4 (self-fence, drain, fencing,
// takeover, the session file, the stage and collect budgets) and I2 for the agent. Each
// subtest's cases run its group's scenario actions in a drawn order, each after up to two
// random actions, then random actions up to maxActions, then the repair phase. The
// coverage verdict over all subtests is printed for the gate.
func TestAgentAgainstControlPlane(t *testing.T) {
	pgURL := pgstoretest.URL(t)
	st := &stats{m: map[string]int{}}
	defer func() { t.Logf("what the cases reached:\n%s", st) }()
	required := agentCoverage(t)
	ran := 0
	for _, g := range groups {
		t.Run(g.name, func(t *testing.T) {
			ran++
			budget := newCaseBudget(2)
			budget.check(t, func(rt *rapid.T) { agentCase(rt, pgURL, st, g.scenarios) })
		})
	}
	agentCoverageVerdict(t, st, required, ran)
}

func agentCase(rt *rapid.T, pgURL string, st *stats, forced []string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	w := newWorld(rt, ctx, pgURL, st)
	defer w.shutdown()
	w.start("")
	w.nodeID = w.ensureLive(tick, "first start").node.NodeID()
	actions := map[string]func(*rapid.T){
		"":          func(*rapid.T) { w.check() },
		"submit-0":  w.submit,
		"submit-1":  w.submit,
		"submit-2":  w.submit,
		"advance-0": w.advanceAction,
		"advance-1": w.advanceAction,
		"stall-0":   w.stallAction,
		"stall-1":   w.stallAction,
		"transfer":  w.transferFault,
		"store":     w.storeFault,
		"drain":     w.drain,
		"evict":     w.evict,
		"supersede": w.supersede,
		"restart":   w.restart,
		"crash-reg": w.crashRegister,
		"crash-run": w.crashRun,
	}
	keys := make([]string, 0, len(actions))
	for k := range actions {
		if k != "" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for range rapid.IntRange(1, 3).Draw(rt, "initial-jobs") {
		w.force(func() { w.submit(rt) })
	}
	scen := w.scenarios(rt)
	for _, name := range rapid.Permutation(forced).Draw(rt, "scenario-order") {
		for range rapid.IntRange(0, 2).Draw(rt, "random-before-scenario") {
			actions[rapid.SampledFrom(keys).Draw(rt, "action")](rt)
			w.check()
		}
		w.force(scen[name])
		w.stats.add("scenario:" + name)
		w.check()
	}
	rt.Repeat(actions)
	w.repair()
}

func newWorld(rt *rapid.T, ctx context.Context, pgURL string, st *stats) *world {
	pg := pgstoretest.Open(rt, pgURL)
	mem := objstore.NewMemory("agentprop-" + strconv.FormatInt(time.Now().UnixNano(), 36))
	blobSrv := httptest.NewServer(mem.Handler())
	rt.Cleanup(blobSrv.Close)
	mem.SetBaseURL(blobSrv.URL)
	fault := objstore.NewFaulty(mem)
	clk := agenttest.NewClock(time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC))
	cfg := control.DefaultConfig()
	cfg.Heartbeat, cfg.Limits.SessionTTL, cfg.DrainGrace = hbEvery, sessionTTL, drainGrace
	cfg.Limits.StageBudget, cfg.Limits.CollectBudget = budget, budget
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if os.Getenv("FLAME_AGENTPROP_LOG") != "" {
		log = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	svc := control.New(pg, objstore.ForControl{S: fault}, clk, cfg, log, nil)
	if err := svc.Start(ctx); err != nil {
		rt.Fatalf("Start: %v", err)
	}
	putImage(rt, ctx, svc, mem, "v1")
	api := httptest.NewServer(httpapi.NewServer(svc, httpapi.ServerConfig{Now: clk.Now}, log))
	rt.Cleanup(api.Close)
	dir, err := os.MkdirTemp("", "flamethrower-agentprop-")
	if err != nil {
		rt.Fatalf("state dir: %v", err)
	}
	rt.Cleanup(func() { _ = os.RemoveAll(dir) })
	w := &world{rt: rt, ctx: ctx, clk: clk, pg: pg, mem: mem, fault: fault, svc: svc, client: httpapi.NewClient(api.URL, ""),
		xfer: httpapi.NewTransfer(), stateDir: dir, log: log, stats: st, trFaults: map[string]int{}, lastReap: clk.Now()}
	return w
}

// putImage tags alpine:<tag> for amd64 with a kernel and a rootfs blob of its own, so the
// agent's first grant on it fetches both (a cached blob is never fetched again).
func putImage(rt *rapid.T, ctx context.Context, svc *control.Service, mem *objstore.Memory, tag string) {
	m := domain.Manifest{Version: 1, Name: "alpine", Tag: tag, InitContract: 1, Archs: map[string]domain.ArchImage{}}
	put := func(body string) domain.Digest {
		d := domain.DigestOf([]byte(body))
		if err := mem.Put(ctx, domain.BlobKey(d).String(), []byte(body)); err != nil {
			rt.Fatalf("put blob: %v", err)
		}
		return d
	}
	m.Archs[domain.ArchAMD64] = domain.ArchImage{Kernel: put("kernel-agentprop-" + tag), Rootfs: put("rootfs-agentprop-" + tag), BootArgs: "console=ttyS0"}
	if _, err := svc.PutTag(ctx, m, nil); err != nil {
		rt.Fatalf("PutTag: %v", err)
	}
}

// shutdown kills the last instance (kill -9) and waits for it to let go.
func (w *world) shutdown() {
	w.liftStall()
	if in := w.current(); in != nil {
		in.die("end of case")
		select {
		case <-in.done:
		case <-time.After(20 * time.Second):
		}
	}
}

// ---- case budget and stats ----

// caseBudget caps the cases when -rapid.checks was not given (each case migrates a fresh
// schema and moves real goroutines through clock steps); with -rapid.checks=N all N run.
// Once a case fails every later case runs, so rapid's shrinking still reproduces it.
// (A copy of internal/control's caseBudget: test helpers cannot be shared across
// packages without a helper package.)
type caseBudget struct {
	max    int64
	n      atomic.Int64
	failed atomic.Bool
}

func newCaseBudget(def int) *caseBudget {
	b := &caseBudget{max: int64(def)}
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "rapid.checks" {
			b.max = 0
		}
	})
	return b
}

func (b *caseBudget) check(t *testing.T, prop func(*rapid.T)) {
	t.Helper()
	rapid.Check(t, func(rt *rapid.T) {
		if b.max > 0 && !b.failed.Load() && b.n.Add(1) > b.max {
			return
		}
		defer func() {
			if r := recover(); r != nil {
				b.failed.Store(true)
				panic(r)
			}
			if rt.Failed() {
				b.failed.Store(true)
			}
		}()
		prop(rt)
	})
}

type stats struct {
	mu sync.Mutex
	m  map[string]int
}

func (s *stats) add(k string) {
	s.mu.Lock()
	s.m[k]++
	s.mu.Unlock()
}

func (s *stats) get(k string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.m[k]
}

func (s *stats) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	keys := make([]string, 0, len(s.m))
	for k := range s.m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, k := range keys {
		fmt.Fprintf(&b, "  %-40s %d\n", k, s.m[k])
	}
	return b.String()
}
