// Story: an agent that cannot reach flamed kills its VMs at the self-fence deadline.
//
// What this test proves (PLAN.md section 2.4; Fable review minor): with the control plane
// black-holed (heartbeat calls hang until their 10 s call timeout), every running VM is
// killed once no heartbeat has been accepted for SelfFence, not after the call times out.
// How it probes: the real Node with a fake control plane whose Heartbeat blocks until
// its context ends, SelfFence shortened to 400 ms, and a fake running attempt.
// What it does not prove: real VMs die (demo-s3's store outage and kill points do).
package agent

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/nickstrad/flamethrower/internal/domain"
)

type blackHoleCP struct{ drainCP }

func (c *blackHoleCP) Heartbeat(ctx context.Context, _ HeartbeatReq) (HeartbeatResp, error) {
	<-ctx.Done()
	return HeartbeatResp{}, ctx.Err()
}

func TestSelfFenceKillsOnTimeWhileHeartbeatHangs(t *testing.T) {
	cp := &blackHoleCP{}
	n := NewNode(cp, nil, nil, nil, Config{StateDir: t.TempDir(), Name: "fence-test", Arch: domain.ArchAMD64,
		Capacity: Capacity{VCPUs: 4, MemMiB: 4096, DiskMiB: 1024}, SelfFence: 400 * time.Millisecond,
		CallTimeout: 10 * time.Second, DrainTimeout: time.Second},
		slog.New(slog.NewTextHandler(io.Discard, nil)), nil, nil)
	id, killed := fakeRunning(n, 0)
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	start := time.Now()
	go func() { done <- n.Run(ctx) }()
	deadline := time.After(5 * time.Second)
	for {
		n.mu.Lock()
		why, ok := n.stopped[id]
		n.mu.Unlock()
		if ok {
			if why != domain.ReasonSelfFenced {
				t.Fatalf("attempt stopped as %q; want %q", why, domain.ReasonSelfFenced)
			}
			break
		}
		select {
		case <-deadline:
			t.Fatalf("no self-fence kill %s after the last accepted heartbeat (SelfFence 400 ms)", time.Since(start).Round(time.Millisecond))
		case <-time.After(20 * time.Millisecond):
		}
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("self-fence kill took %s; want about SelfFence + one beat", took)
	}
	stop()
	<-done
	if !*killed {
		t.Fatal("the attempt was not killed")
	}
}
