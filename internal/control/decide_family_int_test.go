// Story: several deciders race to end one job, and some of them never hear back.
//
// What these tests prove (I4, I12, I13, I8): when two to five terminal proposals for one
// job arrive at once (Complete of the live attempt's success or failure, Complete of a
// lost attempt's late success or late failure, Cancel, Cancel again, and the reaper's
// loss path for the live attempt once its lease has run out) and the replies to up to
// two result.json writes are lost: at most one result.json exists and its bytes never
// change across reads, before and after repair; the row is terminal only when
// result.json exists and holds the row's decision byte for byte; once the reaper has run,
// the row is terminal exactly when result.json exists; a SUCCEEDED result names an
// attempt granted in this epoch whose outcome.json exists, says success and carries the
// result's output digest, whose output.tar hashes to it, and whose row is the only
// SUCCEEDED one; every answer that carries a result (an acknowledged cancel included) is
// the published result; a resent call gets the published result; and some sequential
// order of the calls explains every reply, the published result and the charged count.
// The model is kept obvious: the first eligible proposal decides; a success or a cancel
// is eligible while undecided; charging the live attempt happens once, and a failure is
// proposed only when that charge spends the budget; a late failure changes nothing. The
// one non-atomic step is modelled as such: charging and proposing failure are separate
// transactions, so another decision may land between them.
// How they probe: per case, a fresh job on a fresh schema and store prefix; k = 1..3
// attempts are granted, the first k-1 expired by the injected clock and the reaper (so
// they are LOST and charged), and max_attempts is k or k+1. Each attempt's outcome
// (none, success, failure) is drawn and written after the reaper ran, as a late agent
// would. Calls run on real goroutines against the real Service; objstore.Faulty can hold
// the first result write until the others have piled up, and loses the replies of the
// first 0..2 result writes. The reaper then repairs, failed calls are resent, and explain
// (env_int_test.go) searches the orders. Case counts: at most 40 on the in-memory store
// and 10 on SeaweedFS (see submit_family_int_test.go).
// What they do not prove: decisions after a lost database (result_conflict), the
// dispatch_limit path, stop delivery to agents, or crash recovery (kill-point tests do).
// Skips unless FLAME_TEST_PG_URL is set; the SeaweedFS variant also needs
// FLAME_TEST_S3_ENDPOINT.
package control_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/nickstrad/flamethrower/internal/control"
	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/objstore"
)

// decideModel is the obvious model of one job's end: decided is "" until the first
// eligible proposal, then "success:<attempt>", "cancel" or "failure". live is the one
// attempt still LEASED when the family starts; the others are LOST and already charged.
type decideModel struct {
	decided     string
	charged     int
	max         int
	live        string // the live attempt's ID
	liveSuccess bool   // its outcome.json says success
	liveSettled bool   // it has been charged (failure Complete, or the reaper's loss path)
	mustEnd     string // a decision some call saw published before the model reached it
	// pendingFailure: a call charged the live attempt and spent the budget, but another
	// call's decision landed before its failure proposal; someone else must decide.
	pendingFailure bool
}

// seen accepts an answer that carries a published result the model has not reached
// yet: Complete reads the row in a later transaction than the one that took its effect,
// so another call's decision may land in between. The job must then end with it.
func (m decideModel) seen(got string) (decideModel, bool) {
	switch {
	case got == "none" || got == m.decided:
		return m, true
	case m.decided != "" || (m.mustEnd != "" && m.mustEnd != got):
		return m, false
	}
	m.mustEnd = got
	return m, true
}

// resultKeyOf names a published result the way the model does.
func resultKeyOf(r *domain.Result) string {
	if r == nil {
		return "none"
	}
	switch r.State {
	case domain.JobSucceeded:
		if r.WinningAttempt == nil {
			return "success:?"
		}
		return "success:" + r.WinningAttempt.String()
	case domain.JobCancelled:
		return "cancel"
	case domain.JobFailed:
		return "failure"
	}
	return "?" + string(r.State)
}

// decideReply is one call's answer.
type decideReply struct {
	recorded bool
	result   *domain.Result
	infra    bool
}

func (r decideReply) String() string {
	if r.infra {
		return "infra-error"
	}
	return fmt.Sprintf("recorded=%v result=%s", r.recorded, resultKeyOf(r.result))
}

func classifyDecide(t *rapid.T, what string, ans control.CompleteAnswer, err error) decideReply {
	switch {
	case err == nil:
		return decideReply{recorded: ans.Recorded, result: ans.Result}
	case errors.Is(err, domain.ErrInfrastructure):
		return decideReply{infra: true}
	}
	t.Fatalf("%s: unexpected error %v", what, err)
	return decideReply{}
}

// kinds of call in a family.
const (
	kSuccess  = "complete-success" // Complete of an attempt whose outcome says success
	kFail     = "complete-failure" // Complete of the live attempt whose outcome says failure
	kLateFail = "complete-late-failure"
	kCancel   = "cancel"
	kReaper   = "reaper" // ReaperTick after the live attempt's lease ran out
)

type decideOp struct {
	kind    string
	attempt domain.AttemptID // for Complete
}

func (o decideOp) name() string {
	if o.kind == kCancel || o.kind == kReaper {
		return o.kind
	}
	return o.kind + "(" + o.attempt.String()[24:] + ")"
}

func (o decideOp) run(ctx context.Context, e *env, job domain.JobID) (control.CompleteAnswer, error) {
	if o.kind == kReaper {
		return control.CompleteAnswer{Recorded: true}, e.svc.ReaperTick(ctx)
	}
	if o.kind == kCancel {
		res, err := e.svc.Cancel(ctx, job)
		if err != nil {
			return control.CompleteAnswer{}, err
		}
		return control.CompleteAnswer{Recorded: true, Result: &res}, nil
	}
	return e.svc.Complete(ctx, o.attempt)
}

// chargeLive charges the live attempt; it reports whether the budget is now spent.
func (m decideModel) chargeLive() (decideModel, bool) {
	m.liveSettled = true
	m.charged++
	return m, m.charged >= m.max
}

// modelCall is what the model predicts for op, given the observed reply r.
func modelCall(op decideOp, r decideReply) call[decideModel] {
	got := resultKeyOf(r.result)
	c := call[decideModel]{name: op.name(), failed: r.infra}
	// Charging and proposing failure are two transactions: the alternative is that
	// another call decided between them (the proposal then reads that decision back).
	failureLostRace := func(m decideModel) (decideModel, bool) {
		if m.decided != "" || m.liveSettled {
			return m, false
		}
		m, spent := m.chargeLive()
		if !spent {
			return m, false
		}
		if r.infra || op.kind == kReaper { // no answer to compare
			m.pendingFailure = true
			return m, true
		}
		if got == "none" || got == "failure" {
			return m, false
		}
		m, ok := m.seen(got)
		m.pendingFailure = true
		return m, ok && r.recorded
	}
	switch op.kind {
	case kSuccess: // eligible while undecided: the attempt is LEASED, RUNNING or LOST
		c.apply = func(m decideModel) (decideModel, bool) {
			if m.decided == "" {
				m.decided = "success:" + op.attempt.String()
			}
			return m, r.recorded && got == m.decided
		}
	case kCancel: // always eligible while undecided; answers the published result
		c.apply = func(m decideModel) (decideModel, bool) {
			if m.decided == "" {
				m.decided = "cancel"
			}
			return m, got == m.decided
		}
	case kFail: // charges the live attempt; proposes failure if that spent the budget
		c.apply = func(m decideModel) (decideModel, bool) {
			if m.decided == "" && !m.liveSettled {
				var spent bool
				if m, spent = m.chargeLive(); spent {
					m.decided = "failure"
					return m, r.recorded && (got == "failure" || r.infra)
				}
			}
			// Nothing to propose: the answer is the published result, if any yet.
			m, ok := m.seen(got)
			return m, ok && r.recorded
		}
		c.alt = failureLostRace
	case kLateFail: // that attempt was charged when it was lost: changes nothing
		c.apply = func(m decideModel) (decideModel, bool) {
			m, ok := m.seen(got)
			return m, ok && r.recorded
		}
	case kReaper: // the live attempt's lease ran out: the loss path
		c.apply = func(m decideModel) (decideModel, bool) {
			if m.decided != "" || m.liveSettled {
				return m, true
			}
			if m.liveSuccess {
				m.decided = "success:" + m.live
				return m, true
			}
			m, spent := m.chargeLive()
			if spent {
				m.decided = "failure"
			}
			return m, true
		}
		c.alt = failureLostRace
	default:
		c.apply = func(m decideModel) (decideModel, bool) { return m, false }
	}
	return c
}

// Pins: I4, I12, I13, I8.
func TestDecideFamilyI4I12(t *testing.T) {
	eachBackend(t, func(t *testing.T, pgURL string, b backend) {
		var n atomic.Int64
		rapid.Check(t, func(rt *rapid.T) {
			k := rapid.IntRange(1, 3).Draw(rt, "attempts")
			spend := rapid.Bool().Draw(rt, "failure-spends-budget")
			roles := make([]string, k)
			for i := range k {
				if i < k-1 {
					roles[i] = rapid.SampledFrom([]string{"none", kSuccess, kLateFail}).Draw(rt, fmt.Sprintf("role%d", i))
				} else {
					roles[i] = rapid.SampledFrom([]string{"none", kSuccess, kFail}).Draw(rt, fmt.Sprintf("role%d", i))
				}
			}
			completes := 0
			for _, r := range roles {
				if r != "none" {
					completes++
				}
			}
			cancels := rapid.IntRange(max(0, 2-completes), min(2, 4-completes)).Draw(rt, "cancels")
			expire := rapid.Bool().Draw(rt, "reaper-expires-live-attempt")
			hold := rapid.Bool().Draw(rt, "hold-first-result-write")
			holdFor := time.Duration(rapid.IntRange(0, 20).Draw(rt, "hold-ms")) * time.Millisecond
			lose := rapid.IntRange(0, 2).Draw(rt, "lost-result-replies")
			if capped(&n, b) {
				return
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
			defer cancel()
			e := newEnv(rt, pgURL, b)
			maxAttempts := k + 1
			if spend {
				maxAttempts = k
			}
			job := domain.NewJobID()
			if _, err := e.svc.Submit(ctx, job, request(0, maxAttempts)); err != nil {
				rt.Fatalf("Submit: %v", err)
			}
			nd := e.register(rt, ctx)

			// Grant k attempts; expire all but the last.
			attempts := make([]domain.AttemptID, k)
			for i := range k {
				gs, err := e.svc.Claim(ctx, nd.sid, domain.NewClaimID(), nodeFree)
				if err != nil || len(gs) != 1 {
					rt.Fatalf("claim %d: %d grants, %v; want 1", i, len(gs), err)
				}
				attempts[i] = gs[0].AttemptID
				if i < k-1 {
					e.clock.Advance(e.cfg.Limits.Lease + time.Second)
					if err := e.svc.ReaperTick(ctx); err != nil {
						rt.Fatalf("ReaperTick: %v", err)
					}
					a, err := e.pg.GetAttempt(ctx, attempts[i])
					if err != nil || a.State != domain.AttemptLost || !a.Settled {
						rt.Fatalf("attempt %d after expiry: %+v, %v; want LOST and charged", i, a, err)
					}
				}
			}
			// The agents' outcomes land late, after the reaper looked.
			var ops []decideOp
			for i, r := range roles {
				if r == "none" {
					continue
				}
				e.writeOutcome(rt, ctx, job, attempts[i], nd, r == kSuccess)
				ops = append(ops, decideOp{kind: r, attempt: attempts[i]})
			}
			for range cancels {
				ops = append(ops, decideOp{kind: kCancel})
			}
			if expire {
				// The live attempt's lease runs out; the reaper races the family.
				e.clock.Advance(e.cfg.Limits.Lease + time.Second)
				ops = append(ops, decideOp{kind: kReaper})
			}

			resultKey := domain.ResultKey(job).String()
			if lose > 0 {
				e.fault.LoseResponses(objstore.OpCreateIfAbsent, objstore.KeyIs(resultKey), lose)
			}
			var bar *objstore.Barrier
			if hold {
				bar = e.fault.Hold(objstore.OpCreateIfAbsent, objstore.Before, objstore.KeyIs(resultKey))
			}

			// The family, at once.
			answers := make([]control.CompleteAnswer, len(ops))
			errs := make([]error, len(ops))
			var wg sync.WaitGroup
			start := make(chan struct{})
			for i, op := range ops {
				wg.Add(1)
				go func() {
					defer wg.Done()
					<-start
					answers[i], errs[i] = op.run(ctx, e, job)
				}()
			}
			allDone := make(chan struct{})
			go func() { wg.Wait(); close(allDone) }()
			close(start)
			if bar != nil {
				// Release once the first result write is held (and the others had holdFor
				// to pile up), or at once if no call reaches the result write.
				arrived := make(chan struct{})
				go func() {
					wctx, wcancel := context.WithCancel(ctx)
					defer wcancel()
					go func() {
						select {
						case <-allDone:
							wcancel()
						case <-wctx.Done():
						}
					}()
					_ = bar.WaitArrived(wctx, 1)
					close(arrived)
				}()
				<-arrived
				time.Sleep(holdFor)
				bar.Release()
			}
			<-allDone
			replies := make([]decideReply, len(ops))
			wave := make([]call[decideModel], len(ops))
			for i, op := range ops {
				replies[i] = classifyDecide(rt, op.name(), answers[i], errs[i])
				wave[i] = modelCall(op, replies[i])
			}

			// Durable state before repair: result.json is stable, and a terminal row agrees.
			before := readStable(rt, ctx, e.raw, resultKey, 3)
			row, err := e.pg.GetJob(ctx, job)
			if err != nil {
				rt.Fatalf("GetJob: %v", err)
			}
			if row.State.Terminal() && (before == nil || !bytes.Equal(before, row.Decision)) {
				rt.Fatalf("row is %s but result.json is %q, decision %q (I4)", row.State, before, row.Decision)
			}
			if row.State == domain.JobFinalizing && before != nil && !bytes.Equal(before, row.Decision) {
				rt.Fatalf("FINALIZING decision %q differs from result.json %q", row.Decision, before)
			}

			// Repair (the reaper publishes FINALIZING rows), then resend every failed call.
			e.fault.Reset()
			if err := e.svc.ReaperTick(ctx); err != nil {
				rt.Fatalf("ReaperTick: %v", err)
			}
			groups := [][]call[decideModel]{wave}
			all := append([]decideReply(nil), replies...)
			for i, op := range ops {
				if !replies[i].infra {
					continue
				}
				ans, err := op.run(ctx, e, job)
				r := classifyDecide(rt, "resend "+op.name(), ans, err)
				if r.infra {
					rt.Fatalf("resend of %s failed with no fault installed", op.name())
				}
				all = append(all, r)
				groups = append(groups, []call[decideModel]{modelCall(op, r)})
			}

			published := readStable(rt, ctx, e.raw, resultKey, 3)
			if before != nil && !bytes.Equal(before, published) {
				rt.Fatalf("result.json changed across repair: %q then %q (I4)", before, published)
			}
			if keys := listKeys(rt, ctx, e.raw, domain.JobPrefix(job)+"result"); len(keys) > 1 {
				rt.Fatalf("result objects %v; want at most one (I4)", keys)
			}
			row, err = e.pg.GetJob(ctx, job)
			if err != nil {
				rt.Fatalf("GetJob: %v", err)
			}
			var res *domain.Result
			if published == nil {
				if row.State.Terminal() || row.State == domain.JobFinalizing {
					rt.Fatalf("row is %s after repair with no result.json (I4)", row.State)
				}
			} else {
				r, err := domain.DecodeResult(published)
				if err != nil {
					rt.Fatalf("result.json unreadable: %v", err)
				}
				res = &r
				if !row.State.Terminal() || row.State != r.State || !bytes.Equal(row.Decision, published) {
					rt.Fatalf("after repair row is %s with decision %q; result.json %q (I4)", row.State, row.Decision, published)
				}
			}
			// Every acknowledged answer that carries a result is the published one (I12:
			// an acknowledged cancel is in the bucket).
			for i, r := range all {
				if r.result != nil && (published == nil || !bytes.Equal(domain.Encode(*r.result), published)) {
					rt.Fatalf("answer %d (%s) carries %q; published %q (I12)", i, r, domain.Encode(*r.result), published)
				}
			}
			atts, err := e.pg.JobAttempts(ctx, job)
			if err != nil {
				rt.Fatalf("JobAttempts: %v", err)
			}
			succeeded := 0
			for _, a := range atts {
				if a.State == domain.AttemptSucceeded {
					succeeded++
				}
			}
			if res != nil && res.State == domain.JobSucceeded {
				checkWinner(rt, ctx, e, job, *res, atts)
				if succeeded != 1 {
					rt.Fatalf("%d SUCCEEDED attempt rows; want exactly the winner", succeeded)
				}
			} else if succeeded != 0 {
				rt.Fatalf("%d SUCCEEDED attempt rows, but the job is %s", succeeded, resultKeyOf(res))
			}

			init := decideModel{charged: k - 1, max: maxAttempts, live: attempts[k-1].String(), liveSuccess: roles[k-1] == kSuccess}
			order, ok := explain(init, groups, func(m decideModel) bool {
				decided := (res == nil && m.decided == "") || (res != nil && m.decided == resultKeyOf(res))
				return decided && m.charged == row.Charged && (m.mustEnd == "" || m.mustEnd == m.decided) &&
					(!m.pendingFailure || m.decided != "")
			})
			if !ok {
				names := make([]string, len(ops))
				for i, op := range ops {
					names[i] = op.name()
				}
				rt.Fatalf("no sequential order explains calls %v replies %v published %s charged %d (I12)",
					names, all, resultKeyOf(res), row.Charged)
			}
			rt.Logf("explained by %v", order)
		})
	})
}

// checkWinner: a result naming a winner names an attempt granted by flamed in this
// epoch, whose outcome.json exists, says success and matches the result, and whose
// output.tar hashes to the result's digest (I4, I13).
func checkWinner(t *rapid.T, ctx context.Context, e *env, job domain.JobID, res domain.Result, atts []control.AttemptRow) {
	w := *res.WinningAttempt
	granted := false
	for _, a := range atts {
		if a.AttemptID == w {
			granted = a.State == domain.AttemptSucceeded
		}
	}
	if !granted {
		t.Fatalf("winner %s has no SUCCEEDED attempt row (I4)", w)
	}
	ob := readStable(t, ctx, e.raw, domain.OutcomeKey(job, w).String(), 2)
	if ob == nil {
		t.Fatalf("winner %s has no outcome.json (I4)", w)
	}
	o, err := domain.DecodeOutcome(ob)
	if err != nil || !o.Success() || o.AttemptID != w || o.JobID != job {
		t.Fatalf("winner's outcome %+v, %v; want success for this job and attempt (I4)", o, err)
	}
	if res.OutputDigest == nil || *o.OutputDigest != *res.OutputDigest {
		t.Fatalf("result digest %v, outcome digest %v (I4)", res.OutputDigest, o.OutputDigest)
	}
	out := readStable(t, ctx, e.raw, domain.OutputKey(job, w).String(), 1)
	if domain.DigestOf(out) != *res.OutputDigest {
		t.Fatalf("winner's output.tar does not hash to the result's digest (I13)")
	}
}
