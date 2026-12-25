// Story: a scenario of the agent property that counts "with a running VM" must act on a
// VM that only the agent's kill can end before the scenario's oracle has looked.
//
// What this test proves: the fence, drain, evict and supersede scenarios, entered with one
// guest already running that has a chosen time left, reuse that guest only when it would
// run past the last moment the scenario's oracle observes, and otherwise start a hang job
// of their own; and each scenario passes on the real agent either way. Astra's review of
// n5-flake (finding 1) showed the fence scenario reusing a guest with 8.5 s left: the
// step past SelfFence counted the region, the guest ended by itself before the second
// look checkSelfFence needs, and the case passed with the self-fence watch disabled. The
// drain scenario had the same edge (a guest with 9 s to 15.9 s left ends inside the
// drain bound, so an agent that ignores flamed's deadline is on time).
// How it probes: one case per scenario and time left, on the property's own world (real
// agent, real control plane, real Postgres, manual clock): one job whose guest runs that
// long, the scenario as soon as the guest runs, then what prepVM did. The cases sit on
// each side of each boundary. With a mutation planted (agent_work/scripts/
// model-mutations.sh --run '^TestScenarioGuestOutlastsTheOracle$' a2-selffence, or
// drain-deadline-ignored) every fence, or drain, case here must fail; that half is run by
// hand, since the gate plants no mutations (agent_work/kb/agent-property.md).
// What it does not prove: that the oracles are complete. An evicted or superseded agent
// that neither kills its VMs nor waits for them is caught; one that waits for the
// self-fence watch to kill them is not, whatever the guest (see fencedLook).
package agentprop_test

import (
	"context"
	"fmt"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/nickstrad/flamethrower/internal/pgstore/pgstoretest"
)

func TestScenarioGuestOutlastsTheOracle(t *testing.T) {
	pgURL := pgstoretest.URL(t)
	const (
		reused = "prepVM: a running VM with long enough left"
		own    = "prepVM: its own hang job"
	)
	cases := []struct {
		scenario string
		left     time.Duration // the guest's time left when the scenario begins
		reuse    bool
	}{
		// Fence: the oracle's second look is up to SelfFence + 4 ticks (9 s) after the last
		// accepted heartbeat; the scenario wants a guest that outlasts its whole stall.
		{"fence", 8500 * time.Millisecond, false}, // the review's case
		{"fence", 9 * time.Second, false},
		{"fence", fenceLook, false},
		{"fence", fenceLook + tick, true},
		// Drain: Run may take drainBound to return.
		{"drain", drainGrace + 2*hbEvery, false}, // what the scenario asked for before
		{"drain", drainBound, false},
		{"drain", drainBound + 2*tick, true},
		// Evict and supersede: the agent is fenced at its next heartbeat.
		{"evict", 2*fencedLook - tick, false},
		{"evict", 2 * fencedLook, true},
		{"supersede", 2*fencedLook - tick, false},
		{"supersede", 2 * fencedLook, true},
	}
	for _, c := range cases {
		t.Run(fmt.Sprintf("%s/%dms-left", c.scenario, c.left.Milliseconds()), func(t *testing.T) {
			newCaseBudget(1).check(t, func(rt *rapid.T) {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
				defer cancel()
				st := &stats{m: map[string]int{}}
				w := newWorld(rt, ctx, pgURL, st)
				defer w.shutdown()
				in := w.start("")
				w.nodeID = w.ensureLive(tick, "first start").node.NodeID()
				w.submitJob("ok", int(c.left.Milliseconds()), "v1")
				var left time.Duration
				w.await("the first guest", in, 10*time.Second, func() bool {
					w.mu.Lock()
					defer w.mu.Unlock()
					for _, v := range w.vms {
						if v.alive && !v.endsBy.IsZero() {
							left = v.endsBy.Sub(w.clk.Now())
							return true
						}
					}
					return false
				})
				if left != c.left {
					rt.Fatalf("fixture: the guest has %s left when the scenario begins; the case is about %s", left, c.left)
				}
				w.force(w.scenarios(rt)[c.scenario])
				w.check()
				t.Logf("%s with a guest that had %s left: reused=%d own-hang-job=%d crossed-SelfFence=%d",
					c.scenario, left, st.get(reused), st.get(own), st.get("self-fence: a running VM crossed SelfFence"))
				if got := st.get(reused) == 1 && st.get(own) == 0; got != c.reuse {
					rt.Fatalf("%s with a guest that had %s left: prepVM reused it %d times and started %d hang jobs of its own; want reuse=%v (the guest must outlast what the scenario's oracle observes)",
						c.scenario, left, st.get(reused), st.get(own), c.reuse)
				}
				if st.get(c.scenario+":with-running-vms") == 0 && c.scenario != "fence" {
					rt.Fatalf("%s: the scenario did not count its region\n%s", c.scenario, st)
				}
			})
		})
	}
}
