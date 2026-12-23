// Story: a grant's stage and collect budgets are protocol time, so they run out on the
// node's Clock, not on the wall clock.
//
// What this test proves (PLAN.md section 2.4, "enforced locally with its monotonic
// timer"; strengthening review finding 2): budgetContext ends its context once d of
// clock time has passed, with cause context.DeadlineExceeded, and not before however long
// the test waits in real time; it ends with its parent, and cancel ends it.
// How it probes: agenttest.Clock, advanced by hand; real-time waits are short and bounded.
// What it does not prove: that runGrant uses it (check-imports.sh fails on any other
// context deadline in internal/agent, and the agent property reaches stage_timeout and
// collect_timeout through it).
package agent

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nickstrad/flamethrower/internal/agent/agenttest"
)

func TestBudgetContextRunsOnTheClock(t *testing.T) {
	clk := agenttest.NewClock(time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC))
	ctx, cancel := budgetContext(context.Background(), clk, 10*time.Second)
	defer cancel()
	select {
	case <-ctx.Done():
		t.Fatal("the budget ended before any clock time passed")
	case <-time.After(50 * time.Millisecond):
	}
	clk.Advance(9 * time.Second)
	select {
	case <-ctx.Done():
		t.Fatal("the budget ended after 9 s of a 10 s budget")
	case <-time.After(50 * time.Millisecond):
	}
	clk.Advance(time.Second)
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the budget did not end 10 s of clock time in")
	}
	if !errors.Is(context.Cause(ctx), context.DeadlineExceeded) {
		t.Fatalf("cause %v, want context.DeadlineExceeded", context.Cause(ctx))
	}
}

func TestBudgetContextEndsWithParentAndCancel(t *testing.T) {
	clk := agenttest.NewClock(time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC))
	parent, pcancel := context.WithCancel(context.Background())
	ctx, cancel := budgetContext(parent, clk, time.Hour)
	defer cancel()
	pcancel()
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("the budget did not end with its parent")
	}
	ctx2, cancel2 := budgetContext(context.Background(), clk, time.Hour)
	cancel2()
	if ctx2.Err() == nil || errors.Is(context.Cause(ctx2), context.DeadlineExceeded) {
		t.Fatalf("cancel: err %v cause %v", ctx2.Err(), context.Cause(ctx2))
	}
	if n := clk.Pending(); n != 0 {
		// The watcher goroutine stops its timer once the context ends; give it a moment.
		deadline := time.Now().Add(2 * time.Second)
		for clk.Pending() != 0 && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		if n = clk.Pending(); n != 0 {
			t.Fatalf("%d clock timers still pending after both budgets ended", n)
		}
	}
}
