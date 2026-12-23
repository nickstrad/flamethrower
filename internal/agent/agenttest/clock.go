// Package agenttest holds test helpers for the node agent. It is linked into no binary
// (agent_work/scripts/check-imports.sh enforces that for every package named *test).
//
// Clock is a manual clock: time stands still until the test calls Advance, which fires
// every timer and ticker that falls due, in order. It satisfies agent.Clock (and
// control.Clock, which needs only Now) without importing either package, so the agent's
// own internal tests can use it too.
//
// It is not a scheduler. The goroutines a timer wakes run on Go's real scheduler; a test
// that advances the clock waits for them in real time (see the agent property in
// internal/agentprop) before it looks at anything.
package agenttest

import (
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

// Clock is a manual clock. The zero value is not usable; use NewClock.
type Clock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*timer
	seq    uint64
	act    atomic.Uint64
}

type timer struct {
	due    time.Time
	seq    uint64 // creation order breaks ties
	period time.Duration
	ch     chan time.Time
	scope  *Scope
}

// NewClock returns a clock reading start.
func NewClock(start time.Time) *Clock { return &Clock{now: start} }

// Now is the clock's time.
func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Activity counts timer and ticker creations, stops and firings. A test polls it to see
// whether anything is still happening.
func (c *Clock) Activity() uint64 { return c.act.Load() }

// Pending is the number of armed timers and tickers.
func (c *Clock) Pending() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.timers)
}

// NewTimer is agent.Clock's NewTimer.
func (c *Clock) NewTimer(d time.Duration) (<-chan time.Time, func() bool) {
	return c.newTimer(d, 0, nil)
}

// NewTicker is agent.Clock's NewTicker.
func (c *Clock) NewTicker(d time.Duration) (<-chan time.Time, func()) {
	if d <= 0 {
		panic("agenttest: non-positive ticker period")
	}
	ch, stop := c.newTimer(d, d, nil)
	return ch, func() { stop() }
}

func (c *Clock) newTimer(d, period time.Duration, s *Scope) (<-chan time.Time, func() bool) {
	c.act.Add(1)
	ch := make(chan time.Time, 1)
	c.mu.Lock()
	if s != nil && s.dead {
		// A dead scope's time has run out: timers fire at once, tickers never.
		if period == 0 {
			ch <- c.now
		}
		c.mu.Unlock()
		return ch, func() bool { return false }
	}
	if period == 0 && d <= 0 {
		ch <- c.now
		c.mu.Unlock()
		return ch, func() bool { return false }
	}
	c.seq++
	t := &timer{due: c.now.Add(d), seq: c.seq, period: period, ch: ch, scope: s}
	c.timers = append(c.timers, t)
	c.mu.Unlock()
	return ch, func() bool { return c.stop(t) }
}

func (c *Clock) stop(t *timer) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i, x := range c.timers {
		if x == t {
			c.timers = append(c.timers[:i], c.timers[i+1:]...)
			c.act.Add(1)
			return true
		}
	}
	return false
}

// Advance moves the clock forward by d, firing every timer and ticker that falls due on
// the way, earliest first, with the clock set to its due time when it fires. A ticker
// whose channel is still full drops the tick, as time.Ticker does.
func (c *Clock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	target := c.now.Add(d)
	for {
		sort.Slice(c.timers, func(i, j int) bool {
			if !c.timers[i].due.Equal(c.timers[j].due) {
				return c.timers[i].due.Before(c.timers[j].due)
			}
			return c.timers[i].seq < c.timers[j].seq
		})
		if len(c.timers) == 0 || c.timers[0].due.After(target) {
			break
		}
		t := c.timers[0]
		if t.due.After(c.now) {
			c.now = t.due
		}
		select {
		case t.ch <- c.now:
		default:
		}
		c.act.Add(1)
		if t.period > 0 {
			t.due = t.due.Add(t.period)
		} else {
			c.timers = c.timers[1:]
		}
	}
	c.now = target
}

// Scope is a view of the clock for one process's worth of goroutines (one agent
// instance). Kill ends the scope's time: its armed timers fire at once, later timers
// fire as soon as they are made, and its tickers never fire again. The property uses it
// so a "crashed" agent instance unwinds promptly in real time without moving the shared
// clock that the live instance and the control plane read.
type Scope struct {
	c    *Clock
	dead bool // guarded by c.mu
}

// Scope returns a new scope of c.
func (c *Clock) Scope() *Scope { return &Scope{c: c} }

// Now is the shared clock's time.
func (s *Scope) Now() time.Time { return s.c.Now() }

// NewTimer is agent.Clock's NewTimer.
func (s *Scope) NewTimer(d time.Duration) (<-chan time.Time, func() bool) {
	return s.c.newTimer(d, 0, s)
}

// NewTicker is agent.Clock's NewTicker.
func (s *Scope) NewTicker(d time.Duration) (<-chan time.Time, func()) {
	if d <= 0 {
		panic("agenttest: non-positive ticker period")
	}
	ch, stop := s.c.newTimer(d, d, s)
	return ch, func() { stop() }
}

// Kill ends the scope's time (see Scope).
func (s *Scope) Kill() {
	c := s.c
	c.mu.Lock()
	defer c.mu.Unlock()
	s.dead = true
	kept := c.timers[:0]
	for _, t := range c.timers {
		if t.scope != s {
			kept = append(kept, t)
			continue
		}
		if t.period == 0 {
			select {
			case t.ch <- c.now:
			default:
			}
		}
		c.act.Add(1)
	}
	c.timers = kept
}
