// Story: an operator drains a node whose agent has gone quiet, and the drain is still
// there when the agent comes back (PLAN.md section 2.4, ruling D27).
//
// What this file proves: it holds one forced scenario of TestAgentAgainstControlPlane
// (agent_int_test.go has the property and its oracles). The control plane stops answering
// until the reaper marks the node LOST; `flame node drain` (Service.Drain) then answers
// "LOST, drain pending"; the stall ends; the agent is fenced, registers again and is
// told on that session that it is DRAINING, so it stops by itself: Run returns nil, the
// node is LEFT, holds no live attempt and carries no drain mark, and no VM runs. Before
// D27 the drain of a LOST node was dropped and the agent came back ACTIVE, which is why
// the plain drain action waits for an accepted heartbeat first.
// How it probes: the property's world (real Node, real Service over HTTP, real Postgres,
// one manual clock), the hang stall the fence scenario uses, and the bounds of clock
// time below. The coverage verdict requires "drain: of a LOST node, agent came back".
// What it does not prove: a drain of a node that never returns (the mark then waits
// until evict; internal/control's model covers evict of a marked node).
package agentprop_test

import (
	"time"

	"github.com/nickstrad/flamethrower/internal/control"
	"pgregory.net/rapid"
)

// drainLostScenario: stall until the node is LOST, drain it, lift the stall, and wait
// for the agent to return, hear of the drain and leave.
func (w *world) drainLostScenario(rt *rapid.T) {
	w.quiet()
	in := w.ensureLive(sessionTTL+3*hbEvery+2*maxBackoff, "before the drain of a lost node")
	w.mu.Lock()
	if w.stall == stallNone {
		w.stallCh = make(chan struct{})
	}
	w.stall = stallHang
	w.mu.Unlock()
	w.stats.add("stall:hang")
	start := w.clk.Now()
	for w.nodeRow().State != control.NodeLost {
		if took := w.clk.Now().Sub(start); took > sessionTTL+hbEvery+2*reaperTick || in.finished() {
			rt.Fatalf("drain of a lost node: node is %s %s of clock time into a stall (finished=%v err=%v); want LOST",
				w.nodeRow().State, took, in.finished(), in.err)
		}
		w.advance(tick)
	}
	ans, err := w.svc.Drain(w.ctx, w.nodeID)
	if err != nil {
		rt.Fatalf("Drain of a LOST node: %v", err)
	}
	if ans.Found != control.NodeLost || !ans.Pending {
		rt.Fatalf("Drain of a LOST node answered found=%s pending=%v; want LOST, pending (D27)", ans.Found, ans.Pending)
	}
	if !w.nodeRow().DrainRequested {
		rt.Fatalf("Drain of a LOST node left no drain mark on the node row (D27)")
	}
	w.liftStall()
	// The hung call fails, the next heartbeat is fenced (its VMs die), the agent
	// registers again and that session starts DRAINING; the heartbeat after says so and
	// the agent, holding nothing, Deregisters. A Complete retry in its backoff sleep can
	// hold it one backoff longer, as in drain.
	bound := drainGrace + 3*hbEvery + maxBackoff + 2*tick
	start = w.clk.Now()
	for !in.finished() && w.clk.Now().Sub(start) <= bound {
		w.advance(tick)
	}
	if !in.finished() && !eventually(in.finished, 5*time.Second) {
		rt.Fatalf("drain of a lost node (D27): Run had not returned %s of clock time after the stall ended (bound %s); node is %s",
			w.clk.Now().Sub(start), bound, w.nodeRow().State)
	}
	if !in.returned || in.err != nil {
		rt.Fatalf("drain of a lost node (D27): Run ended with returned=%v err=%v; want nil (exit 0)", in.returned, in.err)
	}
	row := w.nodeRow()
	if row.State != control.NodeLeft || row.DrainRequested {
		rt.Fatalf("drain of a lost node (D27): node is %s, drain mark %v, after the agent finished; want LEFT, no mark", row.State, row.DrainRequested)
	}
	if l := w.liveAttemptsOnNode(); len(l) > 0 {
		rt.Fatalf("drain of a lost node: the node left holding live attempts %v", l)
	}
	if v := w.aliveVMs(nil); len(v) > 0 {
		rt.Fatalf("drain of a lost node: VMs still run after the agent exited: %v", v)
	}
	w.stats.add("drain: of a LOST node, agent came back")
	// The operator starts the agent again: a LEFT node registers anew at once.
	w.start("")
	w.ensureLive(2*hbEvery, "restart after the drain of a lost node")
}
