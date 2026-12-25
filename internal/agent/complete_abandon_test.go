// Story: a Complete that flamed never answers cannot hold a node past the moment it
// stops waiting for its attempts.
//
// What these tests prove: an attempt whose outcome is uploaded repeats Complete until a
// definite answer (PLAN.md section 2.3, late success), and that retry is ended by
// exactly two things. (1) The drain deadline, whether the drain came from flamed
// (`flame node drain`) or from SIGTERM: Run does not return before the deadline while
// Complete is unanswered, and returns once the node's clock reaches it, whether Complete
// was failing at once (the retry sits in a backoff sleep) or hanging (a call is in
// flight). (2) The exit after a `superseded` fence. In both the abandoned Complete is
// logged with the attempt ID and the reason, and the attempt is neither released nor
// reported stopped nor forgotten: it stays held, and what flamed does with the uploaded
// outcome is flamed's to decide (PLAN.md section 2.3, "When the outcome is read").
// Nothing else ends the retry: a stop of the attempt does not, and without a drain the
// retry goes on until flamed answers.
// How they probe: the real Node on a manual clock, with the real runGrant driven
// through a failed stage (so no VM is needed): the stage_timeout outcome is uploaded
// through a fake transfer and Complete meets a fake control plane that never answers.
// The test learns the drain deadline from the drain timer the node arms on its clock,
// and moves the clock exactly to it. The driver never sleeps and never polls: before it
// moves the clock again it blocks on the event that says the goroutines the last step
// woke are parked again (the heartbeat loop armed its next sleep, which it does only
// after it has acted on the reply; the retry armed its next backoff). A heartbeat reply
// that carries a stop, a drain or a fence can be held back ("slow-reply") until the
// driver has seen it chosen, which is the widest that gap gets. Real time appears only
// as a watchdog that fails a case whose goroutine is stuck.
// What they do not prove: flamed's side (TestModelControlPlane and the membership
// families cover the loss path), in particular that the outcome of an abandoned Complete
// is ever used: it is not when flamed had already declared the attempt LOST. Nor that a
// real flamed is reached again
// (TestAgentAgainstControlPlane drains the real agent against the real control plane).
package agent

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/nickstrad/flamethrower/internal/agent/agenttest"
	"github.com/nickstrad/flamethrower/internal/domain"
)

const retryStep = 500 * time.Millisecond // one clock step

// retryCP is a control plane whose Complete does not answer: it fails retryably at once
// ("fail") or blocks until the call's context ends ("hang"). With answerAt > 0 the
// answerAt-th call is answered.
type retryCP struct {
	mode     string
	answerAt int
	ev       *events
	// slow: a heartbeat reply that carries news (a stop, a drain, a fence) is chosen,
	// shown to the test (stopSent, drainSent, fenceSent) and then held until the test
	// lets it go. It models a reply delayed on the wire or a descheduled heartbeat
	// goroutine, with no sleep.
	slow    bool
	release chan struct{}

	mu         sync.Mutex
	registered bool
	completes  int
	answered   bool
	draining   bool
	drainIn    time.Duration
	superseded bool
	stop       []domain.AttemptID
	stopSent   bool
	drainSent  bool
	fenceSent  bool
	holding    bool // a reply is held (slow)
	stopped    int  // stop reports seen in heartbeats
	released   int
	deregister int
}

func (c *retryCP) get(f func(*retryCP) bool) bool { c.mu.Lock(); defer c.mu.Unlock(); return f(c) }
func (c *retryCP) set(f func(*retryCP))           { c.mu.Lock(); f(c); c.mu.Unlock(); c.ev.notify() }

func (c *retryCP) calls() int { c.mu.Lock(); defer c.mu.Unlock(); return c.completes }

func (c *retryCP) Register(context.Context, RegisterReq) (RegisterResp, error) {
	c.set(func(c *retryCP) { c.registered = true })
	return RegisterResp{Heartbeat: 2 * time.Second, Lease: 10 * time.Second}, nil
}

func (c *retryCP) Heartbeat(_ context.Context, req HeartbeatReq) (HeartbeatResp, error) {
	c.mu.Lock()
	var r HeartbeatResp
	var err error
	news := false
	if c.superseded {
		err = &FencedError{Reason: FenceSuperseded}
		news, c.fenceSent = !c.fenceSent, true
	} else {
		c.stopped += len(req.Stopped)
		r = HeartbeatResp{Accepted: true, Lease: 10 * time.Second, Draining: c.draining, DrainIn: c.drainIn, Stop: c.stop}
		if len(c.stop) > 0 && !c.stopSent {
			news, c.stopSent = true, true
		}
		if c.draining && !c.drainSent {
			news, c.drainSent = true, true
		}
	}
	hold := news && c.slow
	c.holding = hold
	c.mu.Unlock()
	c.ev.notify()
	if hold {
		<-c.release
		c.set(func(c *retryCP) { c.holding = false })
	}
	return r, err
}

func (c *retryCP) Claim(context.Context, domain.SessionID, domain.ClaimID, Capacity) ([]Grant, error) {
	return nil, nil
}

func (c *retryCP) Uploads(_ context.Context, _ domain.SessionID, _ domain.AttemptID, names []string) (map[string]SignedURL, error) {
	m := map[string]SignedURL{}
	for _, name := range names {
		m[name] = SignedURL{Method: "PUT", URL: "fake://" + name}
	}
	return m, nil
}

func (c *retryCP) Complete(ctx context.Context, _ domain.SessionID, _ domain.AttemptID) (CompleteResp, error) {
	c.mu.Lock()
	c.completes++
	answer := c.answerAt > 0 && c.completes >= c.answerAt
	if answer {
		c.answered = true
	}
	c.mu.Unlock()
	c.ev.notify()
	if answer {
		return CompleteResp{Recorded: true}, nil
	}
	if c.mode == "hang" {
		<-ctx.Done()
		return CompleteResp{}, fmt.Errorf("complete: %w", ctx.Err())
	}
	return CompleteResp{}, fmt.Errorf("flamed unreachable (injected): %w", domain.ErrInfrastructure)
}

func (c *retryCP) Release(context.Context, domain.SessionID, domain.AttemptID) error {
	c.set(func(c *retryCP) { c.released++ })
	return nil
}

func (c *retryCP) Deregister(context.Context, domain.SessionID) error {
	c.set(func(c *retryCP) { c.deregister++ })
	return nil
}

// retryTransfer fails every fetch (so the stage fails and no VM is needed) and accepts
// every upload.
type retryTransfer struct{}

func (retryTransfer) Get(context.Context, SignedURL, io.Writer, int64) (int64, error) {
	return 0, errors.New("no such blob (injected)")
}

func (retryTransfer) Put(context.Context, SignedURL, io.Reader, int64) error { return nil }

// events wakes the test's driver whenever something it may be waiting for happened: a
// timer armed on the clock, a call to the control plane, Run returning.
type events struct {
	mu sync.Mutex
	ch chan struct{}
}

func newEvents() *events { return &events{ch: make(chan struct{})} }

func (e *events) notify() { e.mu.Lock(); close(e.ch); e.ch = make(chan struct{}); e.mu.Unlock() }

func (e *events) next() <-chan struct{} { e.mu.Lock(); defer e.mu.Unlock(); return e.ch }

// await blocks until cond holds, woken by events. The watchdog is real time and is not
// a wait the test depends on: it ends a case whose goroutine is stuck.
func (e *events) await(cond func() bool, watchdog time.Duration) bool {
	stuck := time.NewTimer(watchdog)
	defer stuck.Stop()
	for {
		ch := e.next()
		if cond() {
			return true
		}
		select {
		case <-ch:
		case <-stuck.C:
			return cond()
		}
	}
}

// The timer lengths by which the test knows the node's sleeps: the heartbeat interval
// Register answers, and the Complete retry's backoff steps. Nothing else in the node
// arms a timer of these lengths.
const beatEvery = 2 * time.Second

func isBackoff(d time.Duration) bool {
	for try := 0; try <= 5; try++ {
		if d == backoffDelay(try) {
			return true
		}
	}
	return false
}

// sleeper is what the clock has seen of one of the node's sleep loops: how many sleeps
// it has armed and when the latest is due.
type sleeper struct {
	arms int
	due  time.Time
}

// watchClock is the manual clock, noting the sleeps the node arms on it: the heartbeat
// loop's, the Complete retry's, and the one timer of the drain's length. Advance and the
// notes exclude each other, so a noted time is the time the timer was armed at.
type watchClock struct {
	*agenttest.Clock
	ev      *events
	mu      sync.Mutex
	want    time.Duration
	armed   bool
	armedAt time.Time
	beat    sleeper
	retry   sleeper
}

func (c *watchClock) NewTimer(d time.Duration) (<-chan time.Time, func() bool) {
	c.mu.Lock()
	defer c.ev.notify()
	defer c.mu.Unlock()
	now := c.Clock.Now()
	if d == c.want && !c.armed {
		c.armed, c.armedAt = true, now
	}
	switch {
	case d == beatEvery:
		c.beat = sleeper{c.beat.arms + 1, now.Add(d)}
	case isBackoff(d):
		c.retry = sleeper{c.retry.arms + 1, now.Add(d)}
	}
	return c.Clock.NewTimer(d)
}

func (c *watchClock) Advance(d time.Duration) { c.mu.Lock(); defer c.mu.Unlock(); c.Clock.Advance(d) }

func (c *watchClock) watch(d time.Duration) { c.mu.Lock(); defer c.mu.Unlock(); c.want = d }

func (c *watchClock) sleepers() (beat, retry sleeper) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.beat, c.retry
}

func (c *watchClock) drainTimer() (time.Time, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.armedAt, c.armed
}

type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}
func (l *lockedBuf) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// retryWorld is one node with one attempt whose Complete is not answered.
type retryWorld struct {
	t    interface{ Fatalf(string, ...any) }
	ev   *events
	cp   *retryCP
	clk  *watchClock
	n    *Node
	id   domain.AttemptID
	logs *lockedBuf
	done chan struct{} // closed when Run has returned
	err  error         // what Run returned
	stop context.CancelFunc
}

// stuck is the watchdog: real time a goroutine gets to do work that needs no clock time.
const stuck = 10 * time.Second

func (w *retryWorld) await(cond func() bool) bool { return w.ev.await(cond, stuck) }

func (w *retryWorld) returned() bool {
	select {
	case <-w.done:
		return true
	default:
		return false
	}
}

// step moves the clock by d (less than any sleep it watches) and returns once the node
// is ready for the clock to move again: if the heartbeat's sleep fell due, the loop has
// acted on the reply and armed its next sleep; if the retry's backoff fell due, Complete
// was called again and the next backoff is armed (or the call hangs, or was answered).
// A held reply (slow) is let go once the test has seen it chosen.
func (w *retryWorld) step(d time.Duration) {
	beat, retry := w.clk.sleepers()
	calls := w.cp.calls()
	w.clk.Advance(d)
	now := w.clk.Now()
	if beat.arms > 0 && !beat.due.After(now) {
		if w.cp.slow {
			if !w.await(func() bool {
				b, _ := w.clk.sleepers()
				return b.arms > beat.arms || w.returned() || w.cp.get(func(c *retryCP) bool { return c.holding })
			}) {
				w.t.Fatalf("stuck: the heartbeat due at %s was not sent; agent log:\n%s", beat.due.Format("15:04:05.000"), w.logs)
			}
			if w.cp.get(func(c *retryCP) bool { return c.holding }) {
				// The news is chosen and visible to the test, and the agent has not had
				// it: the gap a driver must not spend clock time in.
				if b, _ := w.clk.sleepers(); b.arms != beat.arms {
					w.t.Fatalf("the heartbeat loop went back to sleep while its reply was held")
				}
				w.cp.release <- struct{}{}
			}
		}
		if !w.await(func() bool { b, _ := w.clk.sleepers(); return b.arms > beat.arms || w.returned() }) {
			w.t.Fatalf("stuck: the heartbeat loop did not go back to sleep after the beat due at %s; agent log:\n%s",
				beat.due.Format("15:04:05.000"), w.logs)
		}
	}
	if retry.arms > 0 && !retry.due.After(now) {
		if !w.await(func() bool {
			_, r := w.clk.sleepers()
			return w.returned() || w.cp.get(func(c *retryCP) bool {
				return c.completes > calls && (r.arms > retry.arms || c.answered || c.mode == "hang")
			})
		}) {
			w.t.Fatalf("stuck: the Complete retry did not call again and back off after the sleep due at %s; agent log:\n%s",
				retry.due.Format("15:04:05.000"), w.logs)
		}
	}
}

// advanceUntil steps the clock until cond holds, for at most max of clock time. cond is
// looked at only between steps, when the node is parked.
func (w *retryWorld) advanceUntil(cond func() bool, max time.Duration) bool {
	for moved := time.Duration(0); moved < max; moved += retryStep {
		if cond() {
			return true
		}
		w.step(retryStep)
	}
	return cond()
}

// startRetryWorld runs a node and gives it one attempt, and returns once the attempt's
// outcome is uploaded and its first Complete has been called.
func startRetryWorld(t interface{ Fatalf(string, ...any) }, mode string, answerAt int, drainTimeout time.Duration, slow bool) *retryWorld {
	dir, err := os.MkdirTemp("", "flamethrower-complete-retry-*")
	if err != nil {
		t.Fatalf("temp dir: %v", err)
	}
	ev := newEvents()
	w := &retryWorld{t: t, ev: ev, logs: &lockedBuf{}, done: make(chan struct{}),
		cp:  &retryCP{mode: mode, answerAt: answerAt, ev: ev, slow: slow, release: make(chan struct{})},
		clk: &watchClock{ev: ev, Clock: agenttest.NewClock(time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC))}}
	cache, err := NewBlobCache(dir+"/cache", 1<<20, retryTransfer{})
	if err != nil {
		t.Fatalf("cache: %v", err)
	}
	cache.UseClock(w.clk)
	// SelfFence is out of the way: these cases move the clock in steps the heartbeat
	// keeps up with, but a self-fence kill would only be one more stop of the attempt.
	// CallTimeout is the one wall-clock deadline in the node; it is out of the way too,
	// so a hanging Complete hangs until the node ends it.
	w.n = NewNode(w.cp, retryTransfer{}, nil, cache, Config{StateDir: dir + "/state", Name: "complete-retry", Arch: domain.ArchAMD64,
		Capacity: Capacity{VCPUs: 4, MemMiB: 4096, DiskMiB: 1024}, SelfFence: time.Hour, CallTimeout: time.Hour,
		DrainTimeout: drainTimeout, Clock: w.clk},
		slog.New(slog.NewTextHandler(w.logs, nil)), nil, nil)
	ctx, stop := context.WithCancel(context.Background())
	w.stop = stop
	go func() {
		w.err = w.n.Run(ctx)
		os.RemoveAll(dir)
		close(w.done)
		ev.notify()
	}()
	// Registered, and the heartbeat loop is in its first sleep (the interval Register
	// answered): from here every clock step is one the heartbeat sees.
	if !w.await(func() bool {
		beat, _ := w.clk.sleepers()
		return w.cp.get(func(c *retryCP) bool { return c.registered }) && beat.arms > 0
	}) {
		t.Fatalf("the agent did not register and start its heartbeat")
	}
	// The blob cannot be fetched, so the stage fails, a stage_timeout outcome is
	// uploaded and Complete is called: the real runGrant, with no VM.
	w.id = domain.NewAttemptID()
	w.n.start(Grant{AttemptID: w.id, Spec: domain.Spec{JobID: domain.NewJobID()}, Lease: 10 * time.Second,
		StageBudget: 20 * time.Minute, RunBudget: 20 * time.Minute, CollectBudget: 30 * time.Minute,
		Blobs: []BlobRef{{Role: "kernel", Digest: domain.DigestOf([]byte("kernel")), Size: 6}}})
	// The first Complete is called, and the retry is parked: in its first backoff sleep,
	// or in a call that hangs.
	if !w.await(func() bool {
		_, retry := w.clk.sleepers()
		return w.cp.get(func(c *retryCP) bool { return c.completes >= 1 && (retry.arms > 0 || c.mode == "hang") })
	}) {
		t.Fatalf("the attempt never reached Complete; agent log:\n%s", w.logs)
	}
	return w
}

func (w *retryWorld) holds() bool {
	w.n.mu.Lock()
	defer w.n.mu.Unlock()
	_, ok := w.n.attempts[w.id]
	return ok
}

// stopAttempt has flamed tell the agent to stop the attempt (as for a cancelled or
// decided job) and returns once the agent has acted on the heartbeat reply that carried
// it: step does not return before the heartbeat loop is asleep again.
func (w *retryWorld) stopAttempt() {
	w.cp.set(func(c *retryCP) { c.stop = []domain.AttemptID{w.id} })
	if !w.advanceUntil(func() bool { return w.cp.get(func(c *retryCP) bool { return c.stopSent }) }, 5*time.Second) {
		w.t.Fatalf("no heartbeat carried the stop")
	}
}

func TestCompleteRetryNeverOutlivesTheNode(t *testing.T) {
	rapid.Check(t, func(rt *rapid.T) {
		mode := rapid.SampledFrom([]string{"fail", "hang"}).Draw(rt, "complete")
		end := rapid.SampledFrom([]string{"drain", "sigterm", "superseded"}).Draw(rt, "end")
		// Lengths no other timer of the node has, so the drain timer is recognised.
		deadline := rapid.SampledFrom([]time.Duration{3 * time.Second, 5 * time.Second, 7 * time.Second, 11 * time.Second}).Draw(rt, "deadline")
		tries := 1
		if mode == "fail" {
			tries = rapid.IntRange(1, 6).Draw(rt, "tries-before") // how far into its backoff the retry is
		}
		stopFirst := rapid.Bool().Draw(rt, "stop-first")
		slow := rapid.Bool().Draw(rt, "slow-reply") // replies with news are held until seen

		drainTimeout := 10 * time.Minute
		if end == "sigterm" {
			drainTimeout = deadline
		}
		w := startRetryWorld(rt, mode, 0, drainTimeout, slow)
		defer w.stop()
		if stopFirst {
			w.stopAttempt()
		}
		if !w.advanceUntil(func() bool { return w.cp.get(func(c *retryCP) bool { return c.completes >= tries }) }, 2*time.Minute) {
			rt.Fatalf("Complete was not retried %d times", tries)
		}
		if w.returned() || !w.holds() {
			rt.Fatalf("before anything ended the node: Run returned (%v) or the attempt was forgotten (held=%v)", w.returned(), w.holds())
		}

		wantLog, wantErr := "complete abandoned: the drain deadline ended the retry", error(nil)
		if end == "superseded" {
			wantLog, wantErr = "complete abandoned: the node is shutting down", ErrSuperseded
			w.cp.set(func(c *retryCP) { c.superseded = true })
			// Fenced on the next heartbeat; the agent then exits at once, with no more
			// clock time: the clock stands where that heartbeat was sent.
			if !w.advanceUntil(func() bool { return w.cp.get(func(c *retryCP) bool { return c.fenceSent }) }, beatEvery) {
				rt.Fatalf("superseded: no heartbeat was fenced within one interval")
			}
			if !w.ev.await(w.returned, 3*time.Second) {
				rt.Fatalf("superseded: Run had not returned 3 s of real time after the fence, the clock standing still; "+
					"an unanswered Complete (%s, %d calls) holds the exit; agent log:\n%s", mode, w.cp.calls(), w.logs)
			}
		} else {
			w.clk.watch(deadline)
			armed := func() bool { _, ok := w.clk.drainTimer(); return ok }
			if end == "drain" {
				w.cp.set(func(c *retryCP) { c.draining, c.drainIn = true, deadline })
				// The heartbeat that says DRAINING comes within one interval, and the
				// drain starts from it with no more clock time.
				if !w.advanceUntil(func() bool { return w.cp.get(func(c *retryCP) bool { return c.drainSent }) }, beatEvery) {
					rt.Fatalf("no heartbeat was answered DRAINING within one interval")
				}
			} else {
				w.stop() // SIGTERM
			}
			if !w.await(armed) {
				rt.Fatalf("%s: the agent did not start draining; agent log:\n%s", end, w.logs)
			}
			at, _ := w.clk.drainTimer()
			due := at.Add(deadline)
			for w.clk.Now().Before(due.Add(-retryStep)) {
				w.step(retryStep)
			}
			if w.returned() {
				rt.Fatalf("%s: Run returned %s before the drain deadline with Complete unanswered", end, due.Sub(w.clk.Now()))
			}
			w.clk.Advance(due.Sub(w.clk.Now()))
			// The clock now reads the deadline and does not move again.
			if !w.ev.await(w.returned, 3*time.Second) {
				rt.Fatalf("%s: the drain was held past its deadline: Run had not returned 3 s of real time after the clock reached the deadline (%s); "+
					"an unanswered Complete (%s, %d calls) holds it; agent log:\n%s", end, deadline, mode, w.cp.calls(), w.logs)
			}
		}

		if err := w.err; !errors.Is(err, wantErr) || (wantErr == nil && err != nil) {
			rt.Fatalf("%s: Run returned %v; want %v", end, err, wantErr)
		}
		logs := w.logs.String()
		var line string
		for _, l := range strings.Split(logs, "\n") {
			if strings.Contains(l, wantLog) {
				line = l
			}
		}
		if line == "" || !strings.Contains(line, "attempt_id="+w.id.String()) {
			rt.Fatalf("%s: no log line %q naming attempt %s; agent log:\n%s", end, wantLog, w.id, logs)
		}
		// Left as flamed last knew it: not released, not reported stopped, still held.
		w.cp.mu.Lock()
		released, stopped, deregister := w.cp.released, w.cp.stopped, w.cp.deregister
		w.cp.mu.Unlock()
		if released != 0 || stopped != 0 || !w.holds() {
			rt.Fatalf("%s: an abandoned Complete must leave the attempt held: released=%d stop reports=%d held=%v",
				end, released, stopped, w.holds())
		}
		if want := map[bool]int{true: 0, false: 1}[end == "superseded"]; deregister != want {
			rt.Fatalf("%s: Deregister called %d times; want %d", end, deregister, want)
		}
	})
}

// Without a drain the retry is as dogged as before: a stop of the attempt does not end
// it, and it goes on until flamed answers.
func TestCompleteRetryGoesOnUntilAnsweredWithoutADrain(t *testing.T) {
	const answerAt = 12 // 44.6 s of backoff
	w := startRetryWorld(t, "fail", answerAt, time.Minute, true)
	defer w.stop()
	w.stopAttempt()
	if !w.advanceUntil(func() bool { return w.cp.get(func(c *retryCP) bool { return c.answered }) }, 2*time.Minute) {
		t.Fatalf("Complete was called %d times and never reached its answer at call %d; agent log:\n%s", w.cp.calls(), answerAt, w.logs)
	}
	// SIGTERM with the clock standing still: the drain waits for the attempt's goroutine,
	// which has only its answer to act on, and its deadline (a minute) never comes.
	w.stop()
	if !w.await(w.returned) {
		t.Fatalf("Run did not return after its context ended with Complete answered; agent log:\n%s", w.logs)
	}
	if w.err != nil {
		t.Fatalf("Run: %v", w.err)
	}
	if w.holds() {
		t.Fatal("the attempt is still held after Complete was answered")
	}
	if logs := w.logs.String(); strings.Contains(logs, "abandoned") || !strings.Contains(logs, "msg=completed") {
		t.Fatalf("want a completed attempt and no abandoned Complete; agent log:\n%s", logs)
	}
	if n := w.cp.calls(); n != answerAt {
		t.Fatalf("Complete was called %d times; want %d", n, answerAt)
	}
}
