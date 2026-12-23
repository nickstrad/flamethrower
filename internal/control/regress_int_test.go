// Story: the smallest histories the model property and the families found wrong, kept as
// plain examples.
//
// What these tests prove: a LOST attempt whose late success lost to another decision
// (here a cancel) is still settled, uncharged, so the reaper stops rereading it (I3, I5);
// a fault reading output.tar never charges or fails a job whose outcome says success,
// on either the loss path or Complete (section 2.3 failure eligibility, D11, I12).
// How they probe: one call at a time on the real Service, real Postgres and the in-memory
// store, with the injected clock.
// What they do not prove: the general case (TestModelControlPlane does).
// Skips unless FLAME_TEST_PG_URL is set.
package control_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/objstore"
	"github.com/nickstrad/flamethrower/internal/pgstore/pgstoretest"
)

// The minimal case TestModelControlPlane found: a job is cancelled while its attempt
// runs; the agent finishes anyway and writes a success outcome; the lease runs out and
// the reaper declares the attempt LOST. The loss path proposes the success, Decide
// answers with the standing cancel, and the attempt must still be settled (uncharged:
// the job is decided). Before the fix it stayed LOST and unsettled, and every reaper tick
// read its outcome again (with enough of them, UnsettledLost's limit of 200 would starve
// new losses and their jobs would stay RUNNING).
// Pins: I3 (no charge after the decision), I5 (repair finishes).
func TestLostSuccessAfterCancelIsSettled(t *testing.T) {
	pgURL := pgstoretest.URL(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	e := newEnv(t, pgURL, memoryBackend)
	job := domain.NewJobID()
	if _, err := e.svc.Submit(ctx, job, request(0, 3)); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	n := e.register(t, ctx)
	gs, err := e.svc.Claim(ctx, n.sid, domain.NewClaimID(), nodeFree)
	if err != nil || len(gs) != 1 {
		t.Fatalf("Claim: %d grants, %v", len(gs), err)
	}
	a := gs[0].AttemptID
	if res, err := e.svc.Cancel(ctx, job); err != nil || res.State != domain.JobCancelled {
		t.Fatalf("Cancel: %+v, %v", res, err)
	}
	e.writeOutcome(t, ctx, job, a, n, true)
	e.clock.Advance(e.cfg.Limits.Lease)
	for range 2 {
		if err := e.svc.ReaperTick(ctx); err != nil {
			t.Fatalf("ReaperTick: %v", err)
		}
	}
	att, err := e.pg.GetAttempt(ctx, a)
	if err != nil || att.State != domain.AttemptLost || !att.Settled {
		t.Fatalf("attempt after expiry: %s settled %v (%v); want LOST and settled", att.State, att.Settled, err)
	}
	if uns, err := e.pg.UnsettledLost(ctx, 10); err != nil || len(uns) != 0 {
		t.Fatalf("UnsettledLost = %d attempts, %v; want none", len(uns), err)
	}
	row, err := e.pg.GetJob(ctx, job)
	if err != nil || row.State != domain.JobCancelled || row.Charged != 0 {
		t.Fatalf("job %s charged %d (%v); want CANCELLED with nothing charged", row.State, row.Charged, err)
	}
}

// Fable review finding 1: the loss path read output.tar, got a transient store error, and
// treated it like a digest mismatch: it charged the attempt and, on the job's last
// budgeted attempt, published FAILED over an outcome that says success. The attempt must
// stay LOST and unsettled until the output can be read, then win.
// Pins: section 2.3 (charge only a checked outcome), D11, I12.
func TestLossPathOutputReadFaultIsNotALoss(t *testing.T) {
	pgURL := pgstoretest.URL(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	e := newEnv(t, pgURL, memoryBackend)
	job := domain.NewJobID()
	if _, err := e.svc.Submit(ctx, job, request(0, 1)); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	n := e.register(t, ctx)
	gs, err := e.svc.Claim(ctx, n.sid, domain.NewClaimID(), nodeFree)
	if err != nil || len(gs) != 1 {
		t.Fatalf("Claim: %d grants, %v", len(gs), err)
	}
	a := gs[0].AttemptID
	e.writeOutcome(t, ctx, job, a, n, true)
	e.clock.Advance(e.cfg.Limits.Lease)
	e.fault.FailNext(objstore.OpGetStream, objstore.KeyIs(domain.OutputKey(job, a).String()), 1)
	if err := e.svc.ReaperTick(ctx); err == nil || !errors.Is(err, domain.ErrInfrastructure) {
		t.Fatalf("ReaperTick with the output read failing: %v; want an infrastructure error", err)
	}
	row, err := e.pg.GetJob(ctx, job)
	if err != nil || row.State.Terminal() || row.Charged != 0 {
		t.Fatalf("job after the read fault: %s charged %d (%v); want undecided and uncharged", row.State, row.Charged, err)
	}
	if att, err := e.pg.GetAttempt(ctx, a); err != nil || att.Settled {
		t.Fatalf("attempt after the read fault: %s settled %v (%v); want unsettled", att.State, att.Settled, err)
	}
	if err := e.svc.ReaperTick(ctx); err != nil {
		t.Fatalf("second ReaperTick: %v", err)
	}
	row, err = e.pg.GetJob(ctx, job)
	if err != nil || row.State != domain.JobSucceeded || row.Charged != 0 {
		t.Fatalf("job after repair: %s charged %d (%v); want SUCCEEDED with nothing charged", row.State, row.Charged, err)
	}
}

// The same fault on Complete: the answer must be retryable (infrastructure), not the
// output_invalid validation refusal an agent gives up on, and the resend must win.
func TestCompleteOutputReadFaultIsRetryable(t *testing.T) {
	pgURL := pgstoretest.URL(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	e := newEnv(t, pgURL, memoryBackend)
	job := domain.NewJobID()
	if _, err := e.svc.Submit(ctx, job, request(0, 1)); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	n := e.register(t, ctx)
	gs, err := e.svc.Claim(ctx, n.sid, domain.NewClaimID(), nodeFree)
	if err != nil || len(gs) != 1 {
		t.Fatalf("Claim: %d grants, %v", len(gs), err)
	}
	a := gs[0].AttemptID
	e.writeOutcome(t, ctx, job, a, n, true)
	e.fault.FailNext(objstore.OpGetStream, objstore.KeyIs(domain.OutputKey(job, a).String()), 1)
	_, err = e.svc.Complete(ctx, a)
	if err == nil || errors.Is(err, domain.ErrValidation) || !errors.Is(err, domain.ErrInfrastructure) {
		t.Fatalf("Complete with the output read failing: %v (code %q); want a retryable infrastructure error", err, codeOf(err))
	}
	ans, err := e.svc.Complete(ctx, a)
	if err != nil || ans.Result == nil || ans.Result.State != domain.JobSucceeded {
		t.Fatalf("resent Complete: %+v, %v; want SUCCEEDED", ans, err)
	}
}

// Fable review minor: Release at the dispatch limit put the job back to PENDING before
// the follow-up Decide. If flamed died between the two, Claim skipped the job (limit
// spent) and no sweep looked at a PENDING job: it never ended. Now the job stays RUNNING
// with nothing live, and the reaper's orphan sweep decides it FAILED (dispatch_limit).
// The store's Release is called directly to stand for a flamed that died before Decide.
// Pins: I5 (every job ends), D10.
func TestReleaseAtDispatchLimitStillEnds(t *testing.T) {
	pgURL := pgstoretest.URL(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	e := newEnv(t, pgURL, memoryBackend)
	job := domain.NewJobID()
	if _, err := e.svc.Submit(ctx, job, request(0, 1)); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	n := e.register(t, ctx)
	row, err := e.pg.GetJob(ctx, job)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= row.MaxDispatches; i++ {
		gs, err := e.svc.Claim(ctx, n.sid, domain.NewClaimID(), nodeFree)
		if err != nil || len(gs) != 1 {
			t.Fatalf("Claim %d: %d grants, %v", i, len(gs), err)
		}
		if i < row.MaxDispatches {
			if err := e.svc.Release(ctx, n.sid, gs[0].AttemptID); err != nil {
				t.Fatalf("Release %d: %v", i, err)
			}
			continue
		}
		if _, _, err := e.pg.Release(ctx, n.sid, gs[0].AttemptID, e.clock.Now()); err != nil {
			t.Fatalf("store Release %d: %v", i, err)
		}
	}
	if row, err = e.pg.GetJob(ctx, job); err != nil || row.State == domain.JobPending {
		t.Fatalf("job after the last release: %s (%v); PENDING at the limit is swept by nothing", row.State, err)
	}
	if err := e.svc.ReaperTick(ctx); err != nil {
		t.Fatalf("ReaperTick: %v", err)
	}
	row, err = e.pg.GetJob(ctx, job)
	if err != nil || row.State != domain.JobFailed || row.Reason != domain.ReasonDispatchLimit {
		t.Fatalf("job after the reaper: %s %q (%v); want FAILED dispatch_limit", row.State, row.Reason, err)
	}
}

// Fable review minor: PutTag with an expectation on a tag that does not exist answered
// not_found. The S9 table (PLAN.md section 2.3) sends a replace that finds no tag down the
// create-if-absent path.
func TestPutTagExpectingAbsentTagCreates(t *testing.T) {
	pgURL := pgstoretest.URL(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	e := newEnv(t, pgURL, memoryBackend)
	m := e.manifestFor(t, ctx, "fresh", "3", domain.ArchAMD64)
	got, err := e.svc.PutTag(ctx, m, &e.d1)
	if err != nil {
		t.Fatalf("PutTag on an absent tag with an expectation: %v (code %q); want it created", err, codeOf(err))
	}
	if want := domain.DigestOf(domain.Encode(m)); got != want {
		t.Fatalf("PutTag returned %s; want %s", got, want)
	}
	if _, err := e.svc.PutTag(ctx, m, &e.d1); err != nil {
		t.Fatalf("resent PutTag: %v", err)
	}
}
