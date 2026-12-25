// Story: the agent claims nothing while its disk cannot hold what it has already staged.
//
// What these tests prove (PLAN.md section 4, step 3; D32's companion ruling in 13.1): the
// free disk the agent reports, and the gate that stops it claiming, subtract the full,
// non-sparse size of every drive and log cap it already holds, on top of the reserve.
// A sparse drive takes almost no blocks when staged, so the file system's free space
// alone overstates what is left: with held attempts whose drives would fill the disk,
// the agent sends no Claim. With nothing held it claims again.
// How they probe: the real Node with an injected free-space reading (Config.DiskFree),
// a fake control plane that counts Claim calls, and attempts registered as held the way
// start does.
// What they do not prove: the real statfs reading (cmd/flame-agent wires it unchanged).
package agent

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/nickstrad/flamethrower/internal/domain"
)

func diskGateNode(t *testing.T, cp ControlPlane, free int64) *Node {
	t.Helper()
	return NewNode(cp, nil, nil, nil, Config{StateDir: t.TempDir(), Name: "disk-gate", Arch: domain.ArchAMD64,
		Capacity: Capacity{VCPUs: 8, MemMiB: 16384, DiskMiB: 1 << 20}, DiskReserve: 2 << 30, SelfFence: time.Hour,
		DrainTimeout: time.Second, DiskFree: func(string) (int64, error) { return free, nil }},
		slog.New(slog.NewTextHandler(io.Discard, nil)), nil, nil)
}

func holdStaged(n *Node, diskMiB int) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.attempts[domain.NewAttemptID()] = &held{cancel: func(error) {}, res: Capacity{VCPUs: 1, MemMiB: 128, DiskMiB: diskMiB}}
}

// Pins: PLAN.md section 4 step 3 (the disk gate subtracts staged drives).
func TestDiskGateSubtractsStagedDrives(t *testing.T) {
	// 2 GiB reserve + 300 MiB free beyond it; one held attempt whose drives and log cap
	// take 300 MiB when full.
	n := diskGateNode(t, &drainCP{}, 2<<30+300<<20)
	if got := n.free().DiskMiB; got != 300 {
		t.Fatalf("nothing held: free disk %d MiB; want 300", got)
	}
	holdStaged(n, 300)
	if got := n.free().DiskMiB; got != 0 {
		t.Fatalf("300 MiB staged on 300 MiB free past the reserve: free disk %d MiB; want 0", got)
	}
	holdStaged(n, 100)
	if got := n.free().DiskMiB; got != 0 {
		t.Fatalf("more staged than free: free disk %d MiB; want 0 (never negative)", got)
	}
}

type countingCP struct {
	drainCP
}

func (c *countingCP) Heartbeat(context.Context, HeartbeatReq) (HeartbeatResp, error) {
	return HeartbeatResp{Accepted: true, Lease: 10 * time.Second}, nil
}

func (c *countingCP) claimCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.claims
}

// Pins: PLAN.md section 4 step 3 (the agent claims nothing below the reserve plus staged).
func TestDiskGateStopsClaims(t *testing.T) {
	cp := &countingCP{}
	n := diskGateNode(t, cp, 2<<30+300<<20)
	holdStaged(n, 300)
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- n.Run(ctx) }()
	time.Sleep(1500 * time.Millisecond)
	got := cp.claimCount()
	// Drop the held attempt so the drain at the end does not wait for it.
	n.mu.Lock()
	n.attempts = map[domain.AttemptID]*held{}
	n.mu.Unlock()
	time.Sleep(1500 * time.Millisecond)
	after := cp.claimCount()
	stop()
	if err := <-done; err != nil {
		t.Fatalf("Run: %v", err)
	}
	if got != 0 {
		t.Fatalf("the agent sent %d claims while its staged drives filled the disk; want 0", got)
	}
	if after == 0 {
		t.Fatal("the agent never claimed once the disk was free again (the gate cannot open: test is blind)")
	}
}
