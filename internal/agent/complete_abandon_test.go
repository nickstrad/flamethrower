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
// reported stopped nor forgotten: it is left to flamed's loss path, which reads the
// uploaded outcome when the session ends (PLAN.md section 2.4). Nothing else ends the
// retry: a stop of the attempt does not, and without a drain the retry goes on until
// flamed answers.
// How they probe: the real Node on a manual clock, with the real runGrant driven
// through a failed stage (so no VM is needed): the stage_timeout outcome is uploaded
// through a fake transfer and Complete meets a fake control plane that never answers.
// The test learns the drain deadline from the drain timer the node arms on its clock,
// and moves the clock exactly to it.
// What they do not prove: flamed's side of the loss path (TestModelControlPlane and the
// membership families do), or that a real flamed is reached again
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

	mu         sync.Mutex
	registered bool
	completes  int
	answered   bool
	draining   bool
	drainIn    time.Duration
	superseded bool
	stop       []domain.AttemptID
	stopSent   bool
	stopped    int // stop reports seen in heartbeats
	released   int
	deregister int
}

func (c *retryCP) get(f func(*retryCP) bool) bool { c.mu.Lock(); defer c.mu.Unlock(); return f(c) }
func (c *retryCP) set(f func(*retryCP))           { c.mu.Lock(); defer c.mu.Unlock(); f(c) }

func (c *retryCP) calls() int { c.mu.Lock(); defer c.mu.Unlock(); return c.completes }

func (c *retryCP) Register(context.Context, RegisterReq) (RegisterResp, error) {
	c.set(func(c *retryCP) { c.registered = true })
	return RegisterResp{Heartbeat: 2 * time.Second, Lease: 10 * time.Second}, nil
}

func (c *retryCP) Heartbeat(_ context.Context, req HeartbeatReq) (HeartbeatResp, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.superseded {
		return HeartbeatResp{}, &FencedError{Reason: FenceSuperseded}
	}
	c.stopped += len(req.Stopped)
	r := HeartbeatResp{Accepted: true, Lease: 10 * time.Second, Draining: c.draining, DrainIn: c.drainIn, Stop: c.stop}
	if len(c.stop) > 0 {
		c.stopSent = true
	}
	return r, nil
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

// watchClock is the manual clock, noting when the node arms a timer of one given
// length: the drain timer. Advance and the note exclude each other, so the noted time is
// the time the timer was armed at.
type watchClock struct {
	*agenttest.Clock
	mu      sync.Mutex
	want    time.Duration
	armed   bool
	armedAt time.Time
	seen    map[time.Duration]bool
}

func (c *watchClock) NewTimer(d time.Duration) (<-chan time.Time, func() bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if d == c.want && !c.armed {
		c.armed, c.armedAt = true, c.Clock.Now()
	}
	if c.seen == nil {
		c.seen = map[time.Duration]bool{}
	}
	c.seen[d] = true
	return c.Clock.NewTimer(d)
}

func (c *watchClock) Advance(d time.Duration) { c.mu.Lock(); defer c.mu.Unlock(); c.Clock.Advance(d) }

func (c *watchClock) watch(d time.Duration) { c.mu.Lock(); defer c.mu.Unlock(); c.want = d }

func (c *watchClock) saw(d time.Duration) bool { c.mu.Lock(); defer c.mu.Unlock(); return c.seen[d] }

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
	cp   *retryCP
	clk  *watchClock
	n    *Node
	id   domain.AttemptID
	logs *lockedBuf
	done chan error
	stop context.CancelFunc
}

// eventually waits in real time, without moving the clock, for goroutines to get there.
func eventually(cond func() bool, d time.Duration) bool {
	for end := time.Now().Add(d); ; {
		if cond() {
			return true
		}
		if time.Now().After(end) {
			return false
		}
		time.Sleep(time.Millisecond)
	}
}

// quiet waits in real time until the clock has seen no timer made, stopped or fired for
// a moment: the goroutines the last step woke have gone back to sleep.
func (w *retryWorld) quiet() {
	last, since := w.clk.Activity(), time.Now()
	for end := time.Now().Add(500 * time.Millisecond); time.Now().Before(end); {
		time.Sleep(500 * time.Microsecond)
		if a := w.clk.Activity(); a != last {
			last, since = a, time.Now()
		} else if time.Since(since) > 3*time.Millisecond {
			return
		}
	}
}

// advanceUntil steps the clock until cond holds, for at most max of clock time.
func (w *retryWorld) advanceUntil(cond func() bool, max time.Duration) bool {
	for moved := time.Duration(0); moved < max; moved += retryStep {
		if cond() {
			return true
		}
		w.clk.Advance(retryStep)
		w.quiet()
	}
	return eventually(cond, 3*time.Second)
}

func (w *retryWorld) returned() bool {
	select {
	case err := <-w.done:
		w.done <- err
		return true
	default:
		return false
	}
}

// startRetryWorld runs a node and gives it one attempt, and returns once the attempt's
// outcome is uploaded and its first Complete has been called.
func startRetryWorld(t interface{ Fatalf(string, ...any) }, mode string, answerAt int, drainTimeout time.Duration) *retryWorld {
	dir, err := os.MkdirTemp("", "flamethrower-complete-retry-*")
	if err != nil {
		t.Fatalf("temp dir: %v", err)
	}
	w := &retryWorld{t: t, cp: &retryCP{mode: mode, answerAt: answerAt}, logs: &lockedBuf{}, done: make(chan error, 1),
		clk: &watchClock{Clock: agenttest.NewClock(time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC))}}
	cache, err := NewBlobCache(dir+"/cache", 1<<20, retryTransfer{})
	if err != nil {
		t.Fatalf("cache: %v", err)
	}
	cache.UseClock(w.clk)
	// SelfFence is out of the way: these cases move the clock in steps the heartbeat
	// keeps up with, but a self-fence kill would only be one more stop of the attempt.
	w.n = NewNode(w.cp, retryTransfer{}, nil, cache, Config{StateDir: dir + "/state", Name: "complete-retry", Arch: domain.ArchAMD64,
		Capacity: Capacity{VCPUs: 4, MemMiB: 4096, DiskMiB: 1024}, SelfFence: time.Hour, DrainTimeout: drainTimeout, Clock: w.clk},
		slog.New(slog.NewTextHandler(w.logs, nil)), nil, nil)
	ctx, stop := context.WithCancel(context.Background())
	w.stop = stop
	go func() {
		err := w.n.Run(ctx)
		os.RemoveAll(dir)
		w.done <- err
	}()
	// Registered, and the heartbeat loop is in its first sleep (2 s, the interval
	// Register answered): from here every clock step is one the heartbeat sees.
	if !eventually(func() bool {
		return w.cp.get(func(c *retryCP) bool { return c.registered }) && w.clk.saw(2*time.Second)
	}, 5*time.Second) {
		t.Fatalf("the agent did not register and start its heartbeat")
	}
	// The blob cannot be fetched, so the stage fails, a stage_timeout outcome is
	// uploaded and Complete is called: the real runGrant, with no VM.
	w.id = domain.NewAttemptID()
	w.n.start(Grant{AttemptID: w.id, Spec: domain.Spec{JobID: domain.NewJobID()}, Lease: 10 * time.Second,
		StageBudget: 20 * time.Minute, RunBudget: 20 * time.Minute, CollectBudget: 30 * time.Minute,
		Blobs: []BlobRef{{Role: "kernel", Digest: domain.DigestOf([]byte("kernel")), Size: 6}}})
	if !eventually(func() bool { return w.cp.get(func(c *retryCP) bool { return c.completes >= 1 }) }, 5*time.Second) {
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
// decided job) and waits until a heartbeat carried it.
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

		drainTimeout := 10 * time.Minute
		if end == "sigterm" {
			drainTimeout = deadline
		}
		w := startRetryWorld(rt, mode, 0, drainTimeout)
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
			// Fenced on the next heartbeat (2 s); the agent then exits at once.
			if !w.advanceUntil(w.returned, 2*time.Second+2*retryStep) {
				rt.Fatalf("superseded: Run had not returned one heartbeat after the fence; an unanswered Complete (%s, %d calls) holds the exit; agent log:\n%s",
					mode, w.cp.calls(), w.logs)
			}
		} else {
			w.clk.watch(deadline)
			armed := func() bool { _, ok := w.clk.drainTimer(); return ok }
			if end == "drain" {
				w.cp.set(func(c *retryCP) { c.draining, c.drainIn = true, deadline })
				if !w.advanceUntil(armed, 2*time.Second+2*retryStep) {
					rt.Fatalf("the agent did not start draining within a heartbeat of flamed saying DRAINING")
				}
			} else {
				w.stop() // SIGTERM
				if !eventually(armed, 5*time.Second) {
					rt.Fatalf("the agent did not start draining after its context ended")
				}
			}
			at, _ := w.clk.drainTimer()
			due := at.Add(deadline)
			for w.clk.Now().Before(due.Add(-retryStep)) {
				w.clk.Advance(retryStep)
				w.quiet()
			}
			if w.returned() {
				rt.Fatalf("%s: Run returned %s before the drain deadline with Complete unanswered", end, due.Sub(w.clk.Now()))
			}
			w.clk.Advance(due.Sub(w.clk.Now()))
			// The clock now reads the deadline and does not move again.
			if !eventually(w.returned, 3*time.Second) {
				rt.Fatalf("%s: the drain was held past its deadline: Run had not returned 3 s of real time after the clock reached the deadline (%s); "+
					"an unanswered Complete (%s, %d calls) holds it; agent log:\n%s", end, deadline, mode, w.cp.calls(), w.logs)
			}
		}

		if err := <-w.done; !errors.Is(err, wantErr) || (wantErr == nil && err != nil) {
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
		// Left to flamed's loss path: not released, not reported stopped, still held.
		w.cp.mu.Lock()
		released, stopped, deregister := w.cp.released, w.cp.stopped, w.cp.deregister
		w.cp.mu.Unlock()
		if released != 0 || stopped != 0 || !w.holds() {
			rt.Fatalf("%s: an abandoned Complete must leave the attempt held for the loss path: released=%d stop reports=%d held=%v",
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
	w := startRetryWorld(t, "fail", answerAt, time.Minute)
	defer w.stop()
	w.stopAttempt()
	if !w.advanceUntil(func() bool { return w.cp.get(func(c *retryCP) bool { return c.answered }) }, 2*time.Minute) {
		t.Fatalf("Complete was called %d times and never reached its answer at call %d; agent log:\n%s", w.cp.calls(), answerAt, w.logs)
	}
	if !eventually(func() bool { return !w.holds() }, 3*time.Second) {
		t.Fatal("the attempt is still held after Complete was answered")
	}
	if logs := w.logs.String(); strings.Contains(logs, "abandoned") || !strings.Contains(logs, "msg=completed") {
		t.Fatalf("want a completed attempt and no abandoned Complete; agent log:\n%s", logs)
	}
	w.stop()
	if !eventually(w.returned, 5*time.Second) {
		t.Fatal("Run did not return after its context ended with no attempt held")
	}
	if err := <-w.done; err != nil {
		t.Fatalf("Run: %v", err)
	}
}
