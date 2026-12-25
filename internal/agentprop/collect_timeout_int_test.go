// Story: when the agent's collect budget ends a held outcome upload, flamed must end up
// with the attempt recorded as stopped:collect_timeout, and the agent property's
// collect-timeout scenario must not return before that is so.
//
// What this test proves: after the collect-timeout scenario returns, the very next thing
// can be an evict, a takeover, a kill -9 or a crash while registering, and the attempt
// whose upload was held is still recorded stopped:collect_timeout once the case is
// repaired. Before the scenario waited for the record it returned when the hold ended,
// with the stop report still queued in the agent for its next heartbeat (PLAN.md section
// 2.4: stop reports ride the heartbeat); any of these four ended the session first, flamed
// recorded the attempt as evicted or superseded, and a gate run in which both cases of the
// evict group drew such an order printed coverage 14/15 (about one run in three).
// How it probes: one case per follow-up, on the property's own world (real agent, real
// control plane, real Postgres, manual clock): the scenario, the follow-up with nothing
// in between, the repair phase, then the attempt reasons flamed holds.
// What it does not prove: that a stop report survives the end of its session. It does not
// and is not meant to: an attempt whose report was never sent goes through the loss path
// under the reason its session ended with, and is settled the same way.
package agentprop_test

import (
	"context"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/pgstore/pgstoretest"
)

func TestCollectTimeoutIsRecordedWhateverComesNext(t *testing.T) {
	pgURL := pgstoretest.URL(t)
	want := "attempt reason stopped:" + domain.ReasonCollectTimeout
	next := []struct {
		name string
		do   func(*world, *rapid.T)
	}{
		{"evict", func(w *world, rt *rapid.T) { w.evict(rt) }},
		{"supersede", func(w *world, rt *rapid.T) { w.supersede(rt) }},
		{"restart", func(w *world, rt *rapid.T) { w.restart(rt) }},
		{"crash-at-register", func(w *world, rt *rapid.T) { w.crashRegisterAt(rt, "agent.after_session_file") }},
	}
	for _, n := range next {
		t.Run(n.name, func(t *testing.T) {
			// One case (the order is fixed; the only draw, who ends a takeover's impostor,
			// does not change what is asserted), more with -rapid.checks.
			newCaseBudget(1).check(t, func(rt *rapid.T) {
				ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
				defer cancel()
				st := &stats{m: map[string]int{}}
				w := newWorld(rt, ctx, pgURL, st)
				defer w.shutdown()
				w.start("")
				w.nodeID = w.ensureLive(tick, "first start").node.NodeID()
				w.force(w.scenarios(rt)["collect-timeout"])
				w.force(func() { n.do(w, rt) })
				w.check()
				w.repair()
				if miss := agentMissing(st, []string{"budget: hangPut ended by the budget", want}); len(miss) > 0 {
					rt.Fatalf("after a collect timeout followed at once by %s, the case never reached: %v\nwhat it reached:\n%s", n.name, miss, st)
				}
			})
		})
	}
}
