// Story: the manual clock the agent property runs on fires what falls due, in order,
// and nothing else.
//
// What these tests prove: Advance fires a timer at its due time and not before; timers
// fire earliest first with Now reading each one's due time; a stopped timer never fires;
// a ticker re-arms and drops ticks its reader missed; a killed Scope fires its armed
// timers at once, fires later timers at once, never ticks again, and leaves timers of
// the shared clock alone.
// How they probe: direct calls with expected values worked out by hand.
// What they do not prove: anything about the agent (internal/agentprop does).
package agenttest

import (
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)

func fired(ch <-chan time.Time) (time.Time, bool) {
	select {
	case v := <-ch:
		return v, true
	default:
		return time.Time{}, false
	}
}

func TestTimerFiresAtDueTime(t *testing.T) {
	c := NewClock(t0)
	ch, _ := c.NewTimer(time.Second)
	c.Advance(999 * time.Millisecond)
	if _, ok := fired(ch); ok {
		t.Fatal("timer fired 1 ms early")
	}
	c.Advance(time.Millisecond)
	// Due at t0+1s; Advance has just reached it.
	if v, ok := fired(ch); !ok || !v.Equal(t0.Add(time.Second)) {
		t.Fatalf("fired=%v at %v; want true at t0+1s", ok, v)
	}
	if c.Pending() != 0 {
		t.Fatalf("pending %d after a one-shot fired; want 0", c.Pending())
	}
}

func TestTimersFireInOrderAndStopWorks(t *testing.T) {
	c := NewClock(t0)
	late, _ := c.NewTimer(3 * time.Second)
	early, _ := c.NewTimer(time.Second)
	gone, stop := c.NewTimer(2 * time.Second)
	if !stop() {
		t.Fatal("stop of an armed timer reported false")
	}
	c.Advance(5 * time.Second)
	// early fired at t0+1s and late at t0+3s; the clock ends at t0+5s.
	if v, _ := fired(early); !v.Equal(t0.Add(time.Second)) {
		t.Fatalf("early fired at %v; want t0+1s", v)
	}
	if v, _ := fired(late); !v.Equal(t0.Add(3 * time.Second)) {
		t.Fatalf("late fired at %v; want t0+3s", v)
	}
	if _, ok := fired(gone); ok {
		t.Fatal("a stopped timer fired")
	}
	if !c.Now().Equal(t0.Add(5 * time.Second)) {
		t.Fatalf("Now %v; want t0+5s", c.Now())
	}
}

func TestTickerDropsMissedTicks(t *testing.T) {
	c := NewClock(t0)
	ch, stop := c.NewTicker(250 * time.Millisecond)
	c.Advance(time.Second)
	// Four ticks fell due (250, 500, 750, 1000 ms); the channel holds one, the first.
	if v, _ := fired(ch); !v.Equal(t0.Add(250 * time.Millisecond)) {
		t.Fatalf("first tick %v; want t0+250ms", v)
	}
	if _, ok := fired(ch); ok {
		t.Fatal("ticker buffered more than one tick")
	}
	c.Advance(250 * time.Millisecond)
	if v, _ := fired(ch); !v.Equal(t0.Add(1250 * time.Millisecond)) {
		t.Fatalf("next tick %v; want t0+1250ms", v)
	}
	stop()
	c.Advance(time.Second)
	if _, ok := fired(ch); ok {
		t.Fatal("a stopped ticker ticked")
	}
}

func TestKilledScopeRunsOut(t *testing.T) {
	c := NewClock(t0)
	s := c.Scope()
	armed, _ := s.NewTimer(time.Hour)
	tick, _ := s.NewTicker(time.Second)
	shared, _ := c.NewTimer(time.Hour)
	s.Kill()
	if v, ok := fired(armed); !ok || !v.Equal(t0) {
		t.Fatalf("armed scope timer: fired=%v at %v; want true at t0 (the clock did not move)", ok, v)
	}
	later, _ := s.NewTimer(time.Hour)
	if _, ok := fired(later); !ok {
		t.Fatal("a timer made on a dead scope did not fire at once")
	}
	c.Advance(2 * time.Hour)
	if _, ok := fired(tick); ok {
		t.Fatal("a dead scope's ticker ticked")
	}
	if _, ok := fired(shared); !ok {
		t.Fatal("Kill disturbed a timer of the shared clock")
	}
}
