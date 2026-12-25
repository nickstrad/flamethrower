// Story: an agent that crashes on either side of Register takes its node back at once.
//
// What these tests prove (PLAN.md section 2.4 Register, section 13.1 "the session file is
// written before Register"): an agent killed after flamed accepted its new session, but
// before anything else, is followed by an agent that supersedes that session at once
// instead of being refused node_busy until the session TTL ends; one killed after
// writing the session file but before Register reached flamed is followed by one that
// supersedes the session that was live before. Both restarts register on their first
// round of Register calls.
// How they probe: the real Node with a fake control plane that applies flamed's Register
// rule (a node with a live session refuses node_busy unless supersedes names it; with
// none live, supersedes is ignored: pgstore/membership.go, Register); a crash point
// ends the agent's goroutine with runtime.Goexit, which runs Run's deferred unlock of the
// state directory, as a process exit would free the flock.
// What they do not prove: the real control plane's rule (internal/agentprop runs the
// agent against it with both crash points, now with an immediate bound).
package agent

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/nickstrad/flamethrower/internal/domain"
)

// registryCP holds one node's live session the way flamed does.
type registryCP struct {
	drainCP
	mu    sync.Mutex
	live  *domain.SessionID
	calls []RegisterReq
}

func (c *registryCP) Register(_ context.Context, req RegisterReq) (RegisterResp, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, req)
	if c.live != nil && *c.live != req.SessionID && (req.Supersedes == nil || *req.Supersedes != *c.live) {
		return RegisterResp{}, &FencedError{Reason: FenceNodeBusy}
	}
	sid := req.SessionID
	c.live = &sid
	return RegisterResp{Heartbeat: 20 * time.Millisecond, Lease: time.Second}, nil
}

func (c *registryCP) Heartbeat(_ context.Context, req HeartbeatReq) (HeartbeatResp, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.live == nil || *c.live != req.SessionID {
		return HeartbeatResp{}, &FencedError{Reason: FenceSuperseded}
	}
	return HeartbeatResp{Accepted: true, Lease: time.Second}, nil
}

func (c *registryCP) liveSession() *domain.SessionID {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.live
}

func sessionNode(cp ControlPlane, dir string, crash CrashFunc) *Node {
	return NewNode(cp, nil, nil, nil, Config{StateDir: dir, Name: "session-test", Arch: domain.ArchAMD64,
		Capacity: Capacity{VCPUs: 1, MemMiB: 128, DiskMiB: 64}, SelfFence: time.Hour, DrainTimeout: time.Second,
		DiskFree: func(string) (int64, error) { return 1 << 40, nil }},
		slog.New(slog.NewTextHandler(io.Discard, nil)), crash, nil)
}

// crashOnce starts an agent that dies at point, and waits for it to die.
func crashOnce(t *testing.T, cp ControlPlane, dir, point string) {
	t.Helper()
	died := make(chan struct{})
	n := sessionNode(cp, dir, func(p string) {
		if p == point {
			close(died)
			runtime.Goexit() // Run's deferred calls (the state-directory unlock) still run
		}
	})
	go func() { _ = n.Run(context.Background()) }()
	select {
	case <-died:
	case <-time.After(10 * time.Second):
		t.Fatalf("the agent never reached %s", point)
	}
	// The deferred unlock runs as the goroutine unwinds; wait for the flock to be free.
	for i := 0; i < 200; i++ {
		if unlock, err := lockStateDir(dir); err == nil {
			unlock()
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the crashed agent's state-directory lock was never released")
}

func testCrashThenRestart(t *testing.T, point string) {
	dir := t.TempDir()
	cp := &registryCP{}
	// A previous agent registered s0 and was killed: flamed holds s0 live, the file names it.
	s0 := domain.NewSessionID()
	cp.live = &s0
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "node_id"), []byte(domain.NewNodeID().String()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "session_id"), []byte(s0.String()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	crashOnce(t, cp, dir, point)
	crashed := *cp.liveSession()
	cp.mu.Lock()
	before := len(cp.calls)
	cp.mu.Unlock()

	n := sessionNode(cp, dir, nil)
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- n.Run(ctx) }()
	deadline := time.After(5 * time.Second)
	for {
		if live := cp.liveSession(); live != nil && *live == n.Session() && !live.IsZero() {
			break
		}
		select {
		case err := <-done:
			if errors.Is(err, ErrNodeBusy) {
				t.Fatalf("restart after a crash at %s refused node_busy (live session %s): it would wait out the session TTL", point, crashed)
			}
			t.Fatalf("restart after a crash at %s: Run returned %v", point, err)
		case <-deadline:
			stop()
			t.Fatalf("restart after a crash at %s did not register within 5 s", point)
		case <-time.After(5 * time.Millisecond):
		}
	}
	stop()
	if err := <-done; err != nil {
		t.Fatalf("Run: %v", err)
	}
	cp.mu.Lock()
	defer cp.mu.Unlock()
	if n := len(cp.calls) - before; n > maxSessionCandidates {
		t.Fatalf("the restart made %d Register calls; want at most one per candidate", n)
	}
}

// Pins: PLAN.md 13.1 (session file before Register): a crash after Register landed.
func TestRestartAfterCrashAfterRegisterSupersedesAtOnce(t *testing.T) {
	testCrashThenRestart(t, "agent.after_register")
}

// Pins: PLAN.md 13.1: a crash after the session file was written, before Register landed.
func TestRestartAfterCrashAfterSessionFileSupersedesAtOnce(t *testing.T) {
	testCrashThenRestart(t, "agent.after_session_file")
}

// A torn or foreign session file names fewer candidates, never a wrong one.
func TestSessionFileReadSkipsGarbage(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "session_id")
	a, b := domain.NewSessionID(), domain.NewSessionID()
	if err := os.WriteFile(p, []byte(a.String()+"\nnot-a-session\n"+b.String()[:10]+"\n"+b.String()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got := readSessions(p)
	if len(got) != 2 || got[0] != a || got[1] != b {
		t.Fatalf("read %v; want [%s %s]", got, a, b)
	}
}
