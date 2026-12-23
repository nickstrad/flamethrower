package agent

import (
	"context"
	"time"
)

// Clock is the agent's only source of time: every reading of the time and every timer,
// ticker and sleep in this package goes through it, so a test can drive the agent on a
// clock it advances by hand (internal/agent/agenttest). The method signatures use only
// standard-library types, so any package can declare a subset of this interface (the
// scripted runner in internal/vmm/vmmtest does) without importing this one.
//
// agent_work/scripts/check-imports.sh fails if a direct time.Now, time.Since,
// time.Sleep, time.After, time.NewTimer or time.NewTicker call appears in this package's
// non-test code outside this file.
//
// The protocol's budgets are clock time too: the stage and collect budgets of a grant
// (PLAN.md section 2.4, "enforced locally with its monotonic timer", which produce
// stage_timeout and collect_timeout) end their context through budgetContext. Only the
// call deadlines (Config.CallTimeout and Config.ClaimTimeout) are set with
// context.WithTimeout on the wall clock: they bound how long one real network call may
// take, not anything the protocol measures. check-imports.sh fails on any other
// context.WithTimeout or context.WithDeadline in this package.
type Clock interface {
	Now() time.Time
	// NewTimer returns a channel that receives once, d from now, and a function that
	// stops the timer (reporting whether it stopped it before it fired).
	NewTimer(d time.Duration) (<-chan time.Time, func() bool)
	// NewTicker returns a channel that receives every d (dropping ticks a slow reader
	// misses, as time.Ticker does) and a function that stops it.
	NewTicker(d time.Duration) (<-chan time.Time, func())
}

// RealClock is the wall clock. NewNode, NewBlobCache and RunAttempt use it unless told
// otherwise.
var RealClock Clock = realClock{}

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }

func (realClock) NewTimer(d time.Duration) (<-chan time.Time, func() bool) {
	t := time.NewTimer(d)
	return t.C, t.Stop
}

func (realClock) NewTicker(d time.Duration) (<-chan time.Time, func()) {
	t := time.NewTicker(d)
	return t.C, t.Stop
}

func clockOr(c Clock) Clock {
	if c == nil {
		return RealClock
	}
	return c
}

// sleepClock waits d on c, or until ctx ends; it reports whether the full d passed.
func sleepClock(ctx context.Context, c Clock, d time.Duration) bool {
	ch, stop := c.NewTimer(d)
	defer stop()
	select {
	case <-ctx.Done():
		return false
	case <-ch:
		return true
	}
}

// budgetContext returns a context that ends d of clock time from now (with cause
// context.DeadlineExceeded), or when parent ends, or when cancel is called. It is how a
// protocol budget is enforced on the node's Clock rather than on the wall clock.
func budgetContext(parent context.Context, c Clock, d time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancelCause(parent)
	ch, stop := c.NewTimer(d)
	go func() {
		defer stop()
		select {
		case <-ch:
			cancel(context.DeadlineExceeded)
		case <-ctx.Done():
		}
	}()
	return ctx, func() { cancel(context.Canceled) }
}
