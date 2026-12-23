// Story: `flame node drain` ends an agent the way SIGTERM does.
//
// What these tests prove: when a heartbeat answer says the node is DRAINING, the agent
// stops claiming, lets running attempts run until the deadline flamed gave, kills the
// rest and hands them back with Release, deregisters, and Run returns nil (exit 0)
// without any signal (PLAN.md section 2.4 Drain; slice 4 "a drained node hands work
// back"). Fable review finding 3: before the fix the agent only stopped claiming.
// How they probe: the real Node with a fake control plane; a running attempt is a
// goroutine registered with the node's bookkeeping that waits for its kill, as runGrant
// does, then reports the stop.
// What they do not prove: a real VM is killed (demo-s4 drains a node running real VMs
// and waits for it to reach LEFT).
package agent

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/nickstrad/flamethrower/internal/domain"
)

type drainCP struct {
	drainIn time.Duration

	mu         sync.Mutex
	released   []domain.AttemptID
	deregister int
	claims     int
}

func (c *drainCP) Register(context.Context, RegisterReq) (RegisterResp, error) {
	return RegisterResp{Heartbeat: 20 * time.Millisecond, Lease: time.Second}, nil
}

func (c *drainCP) Heartbeat(context.Context, HeartbeatReq) (HeartbeatResp, error) {
	return HeartbeatResp{Accepted: true, Lease: time.Second, Draining: true, DrainIn: c.drainIn}, nil
}

func (c *drainCP) Claim(ctx context.Context, _ domain.SessionID, _ domain.ClaimID, _ Capacity) ([]Grant, error) {
	c.mu.Lock()
	c.claims++
	c.mu.Unlock()
	return nil, nil
}

func (c *drainCP) Uploads(context.Context, domain.SessionID, domain.AttemptID, []string) (map[string]SignedURL, error) {
	return nil, nil
}

func (c *drainCP) Complete(context.Context, domain.SessionID, domain.AttemptID) (CompleteResp, error) {
	return CompleteResp{}, nil
}

func (c *drainCP) Release(_ context.Context, _ domain.SessionID, aid domain.AttemptID) error {
	c.mu.Lock()
	c.released = append(c.released, aid)
	c.mu.Unlock()
	return nil
}

func (c *drainCP) Deregister(context.Context, domain.SessionID) error {
	c.mu.Lock()
	c.deregister++
	c.mu.Unlock()
	return nil
}

// fakeRunning registers one running attempt that ends only when killed, or by itself
// after finishAfter if that is positive.
func fakeRunning(n *Node, finishAfter time.Duration) (domain.AttemptID, *bool) {
	id := domain.NewAttemptID()
	actx, cancel := context.WithCancelCause(context.Background())
	n.mu.Lock()
	n.attempts[id] = &held{cancel: cancel, res: Capacity{VCPUs: 1, MemMiB: 128}}
	n.mu.Unlock()
	killed := new(bool)
	n.wg.Add(1)
	go func() {
		defer n.wg.Done()
		var done <-chan time.Time
		if finishAfter > 0 {
			done = time.After(finishAfter)
		}
		select {
		case <-actx.Done():
			*killed = true
			n.reportStopped(id, context.Cause(actx))
		case <-done:
			n.forget(id)
		}
	}()
	return id, killed
}

func runDrain(t *testing.T, cp *drainCP, finishAfter time.Duration) (domain.AttemptID, bool, time.Duration) {
	t.Helper()
	n := NewNode(cp, nil, nil, nil, Config{StateDir: t.TempDir(), Name: "drain-test", Arch: domain.ArchAMD64,
		Capacity: Capacity{VCPUs: 4, MemMiB: 4096, DiskMiB: 1024}, DrainTimeout: time.Minute},
		slog.New(slog.NewTextHandler(io.Discard, nil)), nil, nil)
	id, killed := fakeRunning(n, finishAfter)
	start := time.Now()
	done := make(chan error, 1)
	go func() { done <- n.Run(context.Background()) }() // never cancelled: no signal
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run after drain: %v; want nil (exit 0)", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return 10 s after flamed said DRAINING (the drain never finished)")
	}
	cp.mu.Lock()
	defer cp.mu.Unlock()
	if cp.deregister != 1 {
		t.Fatalf("Deregister called %d times; want 1", cp.deregister)
	}
	return id, *killed, time.Since(start)
}

func TestDrainFromControlPlaneKillsAndReleasesAtDeadline(t *testing.T) {
	cp := &drainCP{drainIn: 300 * time.Millisecond}
	id, killed, took := runDrain(t, cp, 0)
	if !killed {
		t.Fatal("the running attempt was not killed at the drain deadline")
	}
	if len(cp.released) != 1 || cp.released[0] != id {
		t.Fatalf("released %v; want [%s]", cp.released, id)
	}
	if took < 300*time.Millisecond {
		t.Fatalf("drain ended after %s, before the deadline", took)
	}
}

func TestDrainFromControlPlaneLetsAttemptsFinish(t *testing.T) {
	cp := &drainCP{drainIn: 5 * time.Second}
	_, killed, took := runDrain(t, cp, 200*time.Millisecond)
	if killed || len(cp.released) != 0 {
		t.Fatalf("an attempt that finished before the deadline was killed (%v) or released (%v)", killed, cp.released)
	}
	if took > 4*time.Second {
		t.Fatalf("drain waited %s after the last attempt finished", took)
	}
}

