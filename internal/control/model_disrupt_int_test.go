// Story: inside the model property, any object-store call the control plane makes may
// fail or lose its reply, and the process may die at any named crash point; the client
// retries and the reaper runs, and the result must be what the undisturbed call gives.
//
// What these tests prove (with TestModelControlPlane, which draws the disrupt action;
// I3, I4, I12 and section 2.3's "an attempt is charged only after its outcome was
// checked"): for every generated history, a call made while one store operation it
// reaches (Get, GetStream, Head, CreateIfAbsent, PresignGet: the operations the
// modelled calls make) fails before reaching the store or loses its reply after the
// store acted, on the 1st, 2nd or 3rd matching call, or while flamed dies at one of the
// control plane's crash points (submit.after_intent, submit.after_spec,
// decide.after_intent, decide.after_result, loss.before_charge, complete.after_charge)
// and is restarted, then (1) the disrupted call answers ok, an infrastructure error, or
// the same definite answer its retry gives: an injected fault never becomes a verdict
// such as no_outcome or job_id_conflict; (2) the state right after the disrupted call
// keeps every safety invariant (transitions, one live attempt, counts, result bytes);
// (3) after the call is retried with no fault and the reaper ticks once at the same
// instant, the whole state (every job, attempt, node and result.json) equals the model
// that applied the call once, undisturbed: no charge, no terminal state and no lost
// grant whose only cause was the injected fault or crash.
// How they probe: the disrupt action draws a call (submit, resubmit, register, claim,
// replayed claim, heartbeat, complete, cancel, release, evict (also of a node holding
// live attempts whose outcomes it wrote), deregister, reaper, restart), then a fault (operation, fail or lose-reply, which matching call) from the
// operations that call reaches, or a crash point that call can reach. The call's own
// action makes the disrupted call through objstore.Faulty or the crasher (env_int_test.go),
// then makes its normal call again as the retry and updates the model once. Coverage of
// every operation, mode and crash point is a verdict (model_coverage_int_test.go).
// What they do not prove: faults on Postgres (a lost database connection is the
// families' and kill-point demos' business), faults on List, Put, PutStream,
// ReplaceIfMatch, Delete and PresignPut (no modelled call makes them: List is covered
// by the rebuild/GC property, PutStream by the agent's transfer, PresignPut by Uploads,
// which the model does not call), two disruptions in one call, or a crash whose call is
// never retried by anyone (the repair phase's reaper covers what the reaper repairs).
package control_test

import (
	"fmt"
	"slices"

	"pgregory.net/rapid"

	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/objstore"
)

// controlCrashPoints is every crash point in internal/control, in the order a job meets
// them. TestModelDriftGuard fails if the code names one this list does not.
var controlCrashPoints = []string{
	"submit.after_intent", "submit.after_spec", "decide.after_intent", "decide.after_result",
	"loss.before_charge", "complete.after_charge",
}

// disruptOps is every store operation the modelled calls make. TestModelDriftGuard
// checks each objstore.Op is either here or in notModelledOps with a reason.
var disruptOps = []objstore.Op{objstore.OpGet, objstore.OpGetStream, objstore.OpHead, objstore.OpCreateIfAbsent, objstore.OpPresignGet}

// notModelledOps: operations no modelled call makes, and where they are exercised.
var notModelledOps = map[objstore.Op]string{
	objstore.OpList:           "rebuild, GC and log listing: rebuild_int_test.go (I10/I14 property)",
	objstore.OpPut:            "tags and blob uploads (setup only); the agent writes through signed URLs",
	objstore.OpPutStream:      "the agent's transfer (internal/agent), not the control plane",
	objstore.OpReplaceIfMatch: "PutTag moving a tag (submit family)",
	objstore.OpDelete:         "GC only: rebuild_int_test.go",
	objstore.OpPresignPut:     "Uploads, which the model does not call (the fake agent writes directly)",
	objstore.OpPresignHead:    "Uploads (the HEAD an agent sends after a 412 on its own PUT, D32), which the model does not call",
}

// disruptCall is one call the disrupt action can disturb: the store operations it can
// reach and the crash points it can reach.
type disruptCall struct {
	name   string
	ops    []objstore.Op
	points []string
}

var (
	lossOps    = []objstore.Op{objstore.OpGet, objstore.OpGetStream, objstore.OpCreateIfAbsent}
	lossPoints = []string{"loss.before_charge", "decide.after_intent", "decide.after_result"}
	decideOps  = []objstore.Op{objstore.OpCreateIfAbsent, objstore.OpGet}
	decidePts  = []string{"decide.after_intent", "decide.after_result"}
	submitOps  = []objstore.Op{objstore.OpGet, objstore.OpCreateIfAbsent}
	submitPts  = []string{"submit.after_intent", "submit.after_spec"}
)

// completePts: the crash points a Complete can reach. complete.after_charge is listed
// three times: it is reached only by a Complete of a failure outcome that charges, and
// no other call reaches it, so drawn evenly it was the thinnest required event of the
// disruption profile (0 to 7 a run at the default 40 cases, and a run that draws none
// fails the coverage verdict). The two decide points are reached from many other calls.
var completePts = []string{"complete.after_charge", "complete.after_charge", "complete.after_charge",
	"decide.after_intent", "decide.after_result"}

var disruptCalls = []disruptCall{
	{"submit", submitOps, submitPts},
	{"resubmit", submitOps, submitPts},
	{"register", lossOps, lossPoints},
	{"claim", []objstore.Op{objstore.OpHead, objstore.OpPresignGet}, nil},
	{"claim-replay", []objstore.Op{objstore.OpHead, objstore.OpPresignGet}, nil},
	{"claim-busy", []objstore.Op{objstore.OpHead, objstore.OpPresignGet}, nil},
	{"heartbeat", lossOps, lossPoints},
	{"complete", lossOps, completePts},
	{"complete-busy", lossOps, completePts},
	{"cancel", decideOps, decidePts},
	{"release", decideOps, decidePts},
	{"evict", lossOps, lossPoints},
	{"evict-busy", lossOps, lossPoints},
	{"deregister", lossOps, lossPoints},
	{"reaper", lossOps, lossPoints},
	{"restart", []objstore.Op{objstore.OpHead, objstore.OpCreateIfAbsent, objstore.OpGet}, []string{"decide.after_result"}},
}

// disruptWeight: how many times each call appears in the draw.
var disruptWeight = map[string]int{
	"submit": 1, "resubmit": 1, "register": 1, "claim": 1, "claim-replay": 1, "claim-busy": 2, "heartbeat": 1, "complete": 2, "complete-busy": 6,
	"cancel": 2, "release": 1, "evict": 1, "evict-busy": 6, "deregister": 1, "reaper": 3, "restart": 2,
}

// duplicateDiffers are the calls whose plain duplicate is answered differently from one
// call by design, so an undisturbed first try still relaxes the retry's reply check:
// a heartbeat repeated with the same seq is stale (PLAN.md section 2.4).
var duplicateDiffers = []string{"heartbeat"}

// lossPathCalls are the calls that run the loss path (settleLost) for LOST attempts.
var lossPathCalls = []string{"register", "heartbeat", "evict", "evict-busy", "deregister", "reaper"}

// disruption is one drawn fault or crash.
type disruption struct {
	call  string
	op    objstore.Op
	lose  bool
	nth   int
	point string // a crash point; op is unused then
}

func (d disruption) String() string {
	if d.point != "" {
		return "crash at " + d.point
	}
	mode := "fail"
	if d.lose {
		mode = "lose-reply"
	}
	return fmt.Sprintf("%s %s #%d", d.op, mode, d.nth)
}

func drawDisruption(t *rapid.T, c disruptCall) disruption {
	d := disruption{call: c.name}
	if len(c.points) > 0 && rapid.IntRange(0, 1).Draw(t, "disrupt-crash") == 0 {
		d.point = rapid.SampledFrom(c.points).Draw(t, "crash-point")
		return d
	}
	d.op = rapid.SampledFrom(c.ops).Draw(t, "fault-op")
	d.lose = rapid.Bool().Draw(t, "fault-lose")
	d.nth = rapid.SampledFrom([]int{1, 1, 1, 2, 3}).Draw(t, "fault-nth")
	return d
}

// drawOutcome draws the outcome an agent writes before a call that may be disrupted.
// Some disruptions can only happen on one kind of outcome: a fault on GetStream fires
// only when the call reads a success's output.tar (verifyOutput), and the
// complete.after_charge crash point is reached only by a Complete that charges a
// failure. When the pending disruption is one of those, the outcome is drawn from the
// kinds that reach it, so the drawn disruption is not decoration. Otherwise kinds as
// given.
func (r *mrun) drawOutcome(t *rapid.T, label string, kinds []string) string {
	if d := r.pending; d != nil {
		switch {
		case d.point == "" && d.op == objstore.OpGetStream:
			return "success"
		case d.point == "complete.after_charge":
			kinds = []string{"failure", "timeout"}
		}
	}
	return rapid.SampledFrom(kinds).Draw(t, label)
}

// disrupted is the disrupt action: draw a call and a disruption, let the call's action
// make the disrupted call and its retry, then tick the reaper once at the same instant
// and compare the whole state with the model.
func (r *mrun) disrupted(t *rapid.T) {
	fns := map[string]func(*rapid.T){
		"submit": r.submit, "resubmit": r.resubmit, "register": r.register, "claim": r.claim,
		"claim-replay": r.replayClaim, "claim-busy": func(*rapid.T) {
			r.makeBusy(jobReq{tag: "stable", arch: domain.ArchAny, vcpus: 1, maxAttempts: 2, timeoutS: 30}, false, true)
		}, "heartbeat": r.heartbeat, "complete": r.complete, "complete-busy": r.completeBusy, "cancel": r.cancel,
		"release": r.release, "evict": r.evict, "evict-busy": r.evictBusy, "deregister": r.deregister, "reaper": r.reaper, "restart": r.restart,
	}
	// Weighted toward the calls with the most steps that can be disturbed.
	weighted := []disruptCall{}
	for _, c := range disruptCalls {
		for range disruptWeight[c.name] {
			weighted = append(weighted, c)
		}
	}
	c := rapid.SampledFrom(weighted).Draw(t, "disrupt-call")
	d := drawDisruption(t, c)
	r.pending = &d
	fns[c.name](t)
	if r.pending != nil {
		// The action returned before making a call (e.g. a fenced or refused one
		// returns early only after its call; this is an action with nothing to act on).
		r.pending = nil
		r.stats["disrupt: no call made"]++
		return
	}
	r.begin("recover: reaper")
	if err := r.e.svc.ReaperTick(r.ctx); err != nil {
		r.fatalf("ReaperTick after a disrupted %s with no fault left: %v", c.name, err)
	}
	r.m.reaper()
	r.lenient = false
	r.done(false)
}

// disrupt makes call under the pending disruption, if there is one: the first try of the
// call an action is about to make. A crash restarts the Service. Afterwards the state
// must keep every safety invariant, and the action's own call is the retry.
func (r *mrun) disrupt(call func() error) {
	r.rt.Helper()
	d := r.pending
	if d == nil {
		return
	}
	r.pending = nil
	fired := false
	if d.point != "" {
		r.e.crash.arm(d.point)
	} else {
		seen := 0
		match := func(string) bool {
			seen++
			if seen == d.nth {
				fired = true
				return true
			}
			return false
		}
		if d.lose {
			r.e.fault.LoseResponses(d.op, match, 1)
		} else {
			r.e.fault.FailNext(d.op, match, 1)
		}
	}
	var err error
	var crash *crashed
	func() {
		defer func() {
			if p := recover(); p != nil {
				c, ok := p.(crashed)
				if !ok {
					panic(p)
				}
				crash = &c
			}
		}()
		err = call()
	}()
	r.e.crash.disarm()
	r.e.fault.Reset()
	r.rt.Logf("  disrupted %s: %s", d.call, d)
	switch {
	case crash != nil:
		r.firstKind = "crashed"
		r.stats["disrupt: crash "+crash.point]++
		r.stats["disrupt: crash "+crash.point+" in "+d.call]++
		if err := r.e.tryRestart(r.ctx); err != nil {
			r.fatalf("restart after a crash at %s: %v", crash.point, err)
		}
	case d.point != "":
		r.firstKind = errKind(err)
		r.stats["disrupt: crash point not reached"]++
	case fired:
		r.firstKind = errKind(err)
		mode := "fail"
		if d.lose {
			mode = "lose-reply"
		}
		r.stats[fmt.Sprintf("disrupt: fault %s %s", d.op, mode)]++
		r.stats[fmt.Sprintf("disrupt: fault %s", d.op)]++
		r.stats["disrupt: fault mode "+mode]++
		if (d.op == objstore.OpGet || d.op == objstore.OpGetStream) && slices.Contains(lossPathCalls, d.call) {
			r.stats["disrupt: read fault in the loss path"]++
		}
		r.stats[fmt.Sprintf("disrupt: fault %s %s in %s -> %s", d.op, mode, d.call, r.firstKind)]++
	default:
		r.firstKind = errKind(err)
		r.stats["disrupt: fault did not fire"]++
	}
	// Only a disruption that happened relaxes the retry's reply check. When the crash
	// point was not reached or the fault did not fire, the first try was an ordinary
	// call and the retry an ordinary duplicate, which must give the model's answer (I8),
	// except for the calls in duplicateDiffers.
	r.lenient = crash != nil || fired || slices.Contains(duplicateDiffers, d.call)
	cur := r.read()
	if len(cur.admitting) > 0 {
		r.stats["disrupt: ADMITTING row left by the first try"]++
	}
	r.safety(r.prev, cur)
	r.prev = cur
}

// checkFirst: a disrupted call's own answer is ok, an infrastructure error, a crash, or
// the definite answer its undisturbed retry gives (got). Anything else is a fault turned
// into a verdict, which a client would act on and never retry.
func (r *mrun) checkFirst(got string) {
	r.rt.Helper()
	first := r.firstKind
	r.firstKind = ""
	if first == "" || slices.Contains([]string{"ok", "infra", "crashed", got}, first) {
		return
	}
	r.fatalf("the disrupted call answered %s, its undisturbed retry %s: an injected infrastructure fault became a definite answer", first, got)
}
