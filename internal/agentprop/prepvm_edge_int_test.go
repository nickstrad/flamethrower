// Story: a scenario of the agent property that counts "with a running VM" must act on a
// VM that only the agent's kill can end before the scenario's oracle has looked, and the
// evict and supersede scenarios must see that kill come from the fencing heartbeat.
//
// What this test proves: the fence, drain, evict and supersede scenarios, entered with one
// guest already running that has a chosen time left, reuse that guest only when it would
// run past the last moment the scenario's oracle observes, and otherwise start a hang job
// of their own; each scenario passes on the real agent either way; and evict and supersede
// each record that the VM they chose was killed by the fencing heartbeat. Astra's review
// of n5-flake (finding 1) showed the fence scenario reusing a guest with 8.5 s left: the
// step past SelfFence counted the region, the guest ended by itself before the second
// look checkSelfFence needs, and the case passed with the self-fence watch disabled. The
// drain scenario had the same edge (a guest with 9 s to 15.9 s left ends inside the
// drain bound, so an agent that ignores flamed's deadline is on time). Astra's confirm
// review (finding 1 again) showed evict and supersede had it too, whatever the guest:
// they waited up to 15.8 s for a new session, or for Run to return, and looked at the VM
// only then, so a guest with 4 s left had ended by itself and a longer one had been
// killed by the self-fence watch. An agent whose fencing path kills nothing and waits for
// its guests passed both, and so did one that answers the fencing 3.5 s late without
// killing or waiting, on the 4 s guest.
// How it probes: one case per scenario and time left, on the property's own world (real
// agent, real control plane, real Postgres, manual clock): one job whose guest runs that
// long, the scenario as soon as the guest runs, then what prepVM did, and for evict and
// supersede the scenario's own count of "the chosen VM was killed by the fencing
// heartbeat" (fencingWatch in agent_int_test.go: the VM is dead one heartbeat and two
// steps after its session ended, before its guest's own end and before the self-fence
// watch is due; the kill's cause is not read, because the watch and the fencing path
// kill with the same one). The reuse cases sit on each side of each boundary; evict and
// supersede also run the review's 20 s guest. With a mutation planted every case of the
// scenario it is for must fail (agent_work/scripts/model-mutations.sh --run
// '^TestScenarioGuestOutlastsTheOracle$/^fence$' a2-selffence; '/^drain$'
// drain-deadline-ignored; '/^(evict|supersede)$' fenced-no-kill and
// fenced-late-no-kill, which are the confirm review's two probes); that half is run by
// hand, since the gate plants no mutations (agent_work/kb/agent-property.md).
// What it does not prove: that the oracles are complete, or anything about the VMs the
// random evict and supersede actions meet: only a scenario's chosen VM is looked at one
// heartbeat after the session ended. A fencing path that kills more than two steps late
// but inside the look (2.5 s) is not told from one that kills at once.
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
		// Evict and supersede: the agent is fenced at its next heartbeat and the scenario
		// looks at the VM two steps after it; the guest must have two heartbeats left
		// (fencedNeed). The 20 s guest is the confirm review's: it outlasts SelfFence too.
		{"evict", 2*hbEvery - tick, false},
		{"evict", 2 * hbEvery, true}, // the confirm review's four-second guest
		{"evict", 20 * time.Second, true},
		{"supersede", 2*hbEvery - tick, false},
		{"supersede", 2 * hbEvery, true},
		{"supersede", 20 * time.Second, true},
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
				began := w.clk.Now()
				w.force(w.scenarios(rt)[c.scenario])
				w.check()
				fenced := st.get(c.scenario + ": the chosen VM was killed by the fencing heartbeat")
				t.Logf("%s with a guest that had %s left: reused=%d own-hang-job=%d crossed-SelfFence=%d killed-by-the-fencing-heartbeat=%d",
					c.scenario, left, st.get(reused), st.get(own), st.get("self-fence: a running VM crossed SelfFence"), fenced)
				w.mu.Lock()
				for _, v := range w.vms {
					if v.alive {
						t.Logf("  VM %s (instance %d): still running", v.attempt, v.gen)
						continue
					}
					t.Logf("  VM %s (instance %d): ended %s after the scenario began, %s before its guest's own end",
						v.attempt, v.gen, v.end.Sub(began), v.endsBy.Sub(v.end))
				}
				w.mu.Unlock()
				if got := st.get(reused) == 1 && st.get(own) == 0; got != c.reuse {
					rt.Fatalf("%s with a guest that had %s left: prepVM reused it %d times and started %d hang jobs of its own; want reuse=%v (the guest must outlast what the scenario's oracle observes)",
						c.scenario, left, st.get(reused), st.get(own), c.reuse)
				}
				if st.get(c.scenario+":with-running-vms") == 0 && c.scenario != "fence" {
					rt.Fatalf("%s: the scenario did not count its region\n%s", c.scenario, st)
				}
				if (c.scenario == "evict" || c.scenario == "supersede") && fenced != 1 {
					rt.Fatalf("%s with a guest that had %s left: the scenario returned without the evidence that the fencing heartbeat killed the VM it chose (counted %d times; want 1): a guest that ends by itself, or one the self-fence watch kills, inside the scenario's wait would pass it\n%s",
						c.scenario, left, fenced, st)
				}
			})
		})
	}
}
