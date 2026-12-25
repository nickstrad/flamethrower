// Story: the self-fence oracle forgives a VM that started while the agent was fenced for
// one watch tick, and that tick is a step of the clock, not a call of the oracle.
//
// What this test proves: checkSelfFence, called again at the clock time at which it first
// found a VM past the bound (the property's post-action w.check() after an action whose
// last clock step made the VM late), neither fails nor spends the allowance; the VM, once
// killed at the next step, passes; and (TestSelfFenceAllowanceIsPerClockStep, on the
// bookkeeping alone) a VM late at two distinct clock steps is still reported, however many
// calls came between. Actions run 51859208543 (main at cbe2533, seed
// 16375349014140196050, drain group) failed healthy code this way: "still running 8.75s
// after the last accepted heartbeat (SelfFence 8s)", from two calls at one clock time
// (agent_work/pain-points/resolved/2026-12-25-selffence-oracle-same-clock-call.md).
// How it probes: a world with no agent and no control plane, holding one instance whose
// last accepted heartbeat is fixed and one VM record; the clock is stepped one watch tick
// at a time and the oracle called as advance calls it after each step, then as the
// property calls it after each action. The watch's kill is played by marking the VM dead.
// What it does not prove: that the agent's watch kills in time (the property, the fence
// scenario and the a2-selffence mutation legs of model-mutations.sh do that), nor that
// the race inside a real step that made the red run happens on this host.
package agentprop_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/nickstrad/flamethrower/internal/agent/agenttest"
)

// fenceWorld is a world reduced to what checkSelfFence and check read.
func fenceWorld(rt *rapid.T) (*world, *instance) {
	clk := agenttest.NewClock(time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC))
	w := &world{rt: rt, ctx: context.Background(), clk: clk, stats: &stats{m: map[string]int{}}, trFaults: map[string]int{}}
	in := &instance{w: w, gen: 1, done: make(chan struct{}), diedCh: make(chan struct{}), registered: true, lastAccepted: clk.Now()}
	w.inst = in
	return w, in
}

// steps moves the clock n watch ticks, calling the oracle after each step as advance does.
func (w *world) steps(n int) {
	for range n {
		w.clk.Advance(tick)
		w.checkSelfFence()
	}
}

// TestSelfFenceOracleSecondCallAtOneClockTime is the witness for the red run: the VM
// first becomes late at an action's last clock step and the post-action check runs at
// the same clock time. It failed before the allowance was counted per clock step.
func TestSelfFenceOracleSecondCallAtOneClockTime(t *testing.T) {
	newCaseBudget(1).check(t, func(rt *rapid.T) { // nothing is drawn: one case
		w, in := fenceWorld(rt)
		// The agent's last heartbeat was accepted at the start; a stall keeps it fenced.
		// 34 quarters (8.5 s) is not yet past the bound (SelfFence + 2 ticks).
		w.steps(34)
		// During the next one-quarter step a claim granted while fenced starts a VM after
		// the watch's tick for that step: late (8.75 s) at the step's own check.
		w.clk.Advance(tick)
		v := &vmRec{gen: in.gen, attempt: "attempt-granted-while-fenced", start: w.clk.Now(), alive: true}
		w.vms = append(w.vms, v)
		w.checkSelfFence() // advance's check at 8.75 s: the allowance is taken
		w.check()          // the property's check after the action, still at 8.75 s
		w.check()          // and an action that does not move the clock, then its check
		// The watch kills the VM at its next tick.
		w.clk.Advance(tick)
		v.alive = false
		w.checkSelfFence()
		w.check()
	})
}

// TestSelfFenceAllowanceIsPerClockStep: the bookkeeping that decides what to report.
func TestSelfFenceAllowanceIsPerClockStep(t *testing.T) {
	t0 := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	at := func(steps int) time.Time { return t0.Add(time.Duration(steps) * tick) }
	vm := map[string]string{"a": "VM a late"}
	both := map[string]string{"a": "VM a late", "b": "VM b late"}
	type call struct {
		now  time.Time
		late map[string]string
		want string // what is reported, joined; "" for nothing
	}
	cases := []struct {
		name  string
		calls []call
	}{
		{"late at one step, called three times there, killed by the next", []call{
			{at(35), vm, ""}, {at(35), vm, ""}, {at(35), vm, ""}, {at(36), nil, ""}}},
		{"late at two distinct steps", []call{
			{at(35), vm, ""}, {at(36), vm, "VM a late"}}},
		{"late at two steps with calls at the first step between", []call{
			{at(35), vm, ""}, {at(35), vm, ""}, {at(36), vm, "VM a late"}}},
		{"late across a clock jump of several steps", []call{
			{at(35), vm, ""}, {at(40), vm, "VM a late"}}},
		{"a second VM late at the same step is forgiven with the first", []call{
			{at(35), vm, ""}, {at(35), both, ""}, {at(36), both, "VM a late; VM b late"}}},
		{"a VM that becomes late at the later call of a step gets its own step", []call{
			{at(35), nil, ""}, {at(35), vm, ""}, {at(36), nil, ""}}},
		{"no VM late in between forgets", []call{
			{at(35), vm, ""}, {at(36), nil, ""}, {at(37), vm, ""}, {at(37), vm, ""}, {at(38), vm, "VM a late"}}},
		{"a VM killed at its step and another late at the next", []call{
			{at(35), vm, ""}, {at(36), map[string]string{"b": "VM b late"}, ""}, {at(37), map[string]string{"b": "VM b late"}, "VM b late"}}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var a fenceAllowance
			for i, k := range c.calls {
				if got := strings.Join(a.observe(k.now, k.late), "; "); got != k.want {
					t.Fatalf("call %d at step %s: reported %q, want %q", i, k.now.Sub(t0), got, k.want)
				}
			}
		})
	}
}
