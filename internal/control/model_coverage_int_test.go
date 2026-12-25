// Story: a model property that never reached a region of the model has said nothing
// about it, so what the cases reached is part of the verdict.
//
// What these tests prove: nothing on their own. coverageVerdict fails
// TestModelControlPlane and TestModelControlPlane_Disruptions when their cases, taken
// together, never reached one of the required events, and prints one line the gate
// reads: "MODEL COVERAGE <test>: <reached>/<required>" and the missing events. The
// required events are derived from the code's state space (model_drift_test.go reads it),
// so a state added to the code is a coverage requirement before the model reaches it:
// every job state the model holds (ADMITTING is a disruption-only state and is required
// in the disruption profile), every attempt state and every node state; the events
// review named (a lease expired by the reaper, a late success that wins, a late success
// that loses, a dispatch-limit failure, a call fenced after a takeover, an expired
// session fenced, a result write that fails and one whose reply is lost) for the base
// profile, with the regions the rulings of 2026-12-25 added (a drain of a LOST node
// remembered, spent at the next register, or dropped by an evict, and a drain kept when
// a DRAINING node vanishes or its session is taken over: D27; a release of a
// live lease, one refused because the lease had expired, with and without a success
// outcome, and one that came after the reaper: D28); and every drawn operation, both
// fault modes, a read fault in the loss path and every control crash point for the
// disruption profile.
// How they probe: the modelStats counters the actions and the safety check keep.
// TestCoverageVerdictFailsWhenMissing is the negative leg: an empty run fails it.
// What they do not prove: that reaching an event exercised it well (the model's
// comparison after every step does that), or coverage of transition paths beyond the
// edges listed.
package control_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/nickstrad/flamethrower/internal/domain"
)

// baseCoverage is what TestModelControlPlane's cases must reach.
func baseCoverage(t *testing.T) []string {
	code := readCodeSpace(t)
	var req []string
	for _, s := range code.jobStates {
		if s != string(domain.JobAdmitting) {
			req = append(req, "reached job "+s)
		}
	}
	for _, s := range code.attStates {
		req = append(req, "reached attempt "+s)
	}
	for _, s := range code.nodeStates {
		req = append(req, "reached node "+s)
	}
	return append(req,
		"reaper: lease expired",
		"reaper: session expired",
		"decided SUCCEEDED by an earlier attempt (late success)",
		"late success loses",
		"decided FAILED:"+domain.ReasonDispatchLimit,
		"decided FAILED:"+domain.ReasonAttemptsExhausted,
		"decided CANCELLED:"+domain.ReasonCancelled,
		"fenced superseded",
		"fenced expired",
		"action complete(known true, fault fail-before, duplicate false)",
		"action complete(known true, fault lose-reply, duplicate false)",
		"edge job RUNNING -> PENDING",
		"edge attempt LOST -> SUCCEEDED",
		// The rulings of 2026-12-25 (PLAN.md section 13.1).
		"drain: of a LOST node, remembered",                         // D27
		"register: a pending drain starts the node DRAINING",        // D27
		"evict: of a LOST node with a drain pending",                // D27: the override drops it
		"reaper: a DRAINING node vanished, its drain is kept",       // D27: drain, then vanish
		"register: a takeover of a DRAINING session stays DRAINING", // D27: restarted in mid-drain
		"release: lease live, ABANDONED",                            // D28: the other side of the comparison
		"release: refused, the lease had expired (LOST)",            // D28
		"release: refused, the lease had expired, success outcome",  // D28: the loss path's outcome check
		"release: after the reaper had expired the lease",           // D28: the other order
	)
}

// disruptCoverage is what TestModelControlPlane_Disruptions's cases must reach.
func disruptCoverage(t *testing.T) []string {
	code := readCodeSpace(t)
	req := []string{"disrupt: fault mode fail", "disrupt: fault mode lose-reply", "disrupt: read fault in the loss path",
		"disrupt: ADMITTING row left by the first try"}
	for _, o := range disruptOps {
		req = append(req, "disrupt: fault "+string(o))
	}
	for _, p := range code.crashPoints {
		req = append(req, "disrupt: crash "+p)
	}
	return req
}

// missing lists the required events the stats never counted.
func missing(stats modelStats, required []string) []string {
	var out []string
	for _, k := range required {
		if stats[k] == 0 {
			out = append(out, k)
		}
	}
	return out
}

// coverageVerdict prints the coverage line and fails the test if a required event was
// never reached.
func coverageVerdict(t *testing.T, stats modelStats, required []string) {
	t.Helper()
	if t.Failed() {
		// The property failed: that is the verdict. Coverage of a failing (and shrinking)
		// run means nothing.
		fmt.Printf("MODEL COVERAGE %s: not judged (the property failed)\n", t.Name())
		return
	}
	miss := missing(stats, required)
	fmt.Printf("MODEL COVERAGE %s: %d/%d\n", t.Name(), len(required)-len(miss), len(required))
	if len(miss) > 0 {
		fmt.Printf("MODEL COVERAGE %s: never reached: %s\n", t.Name(), strings.Join(miss, "; "))
		t.Errorf("coverage: the cases never reached %d required events: %s (run more cases with -rapid.checks=N, "+
			"or change the generator; a property that never reached a region says nothing about it)", len(miss), strings.Join(miss, "; "))
	}
}

// TestCoverageVerdictFailsWhenMissing is the verdict's negative leg.
func TestCoverageVerdictFailsWhenMissing(t *testing.T) {
	req := baseCoverage(t)
	if got := missing(modelStats{}, req); len(got) != len(req) {
		t.Fatalf("an empty run is missing %d of %d required events", len(got), len(req))
	}
	full := modelStats{}
	for _, k := range req {
		full[k] = 1
	}
	if got := missing(full, req); len(got) != 0 {
		t.Fatalf("a run that reached everything is missing %v", got)
	}
	delete(full, "reaper: lease expired")
	if got := missing(full, req); len(got) != 1 || got[0] != "reaper: lease expired" {
		t.Fatalf("a run that never expired a lease is missing %v", got)
	}
}
