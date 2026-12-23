// Story: the smallest histories the model property and the families found wrong, kept as
// plain examples.
//
// What these tests prove: a LOST attempt whose late success lost to another decision
// (here a cancel) is still settled, uncharged, so the reaper stops rereading it (I3, I5).
// How they probe: one call at a time on the real Service, real Postgres and the in-memory
// store, with the injected clock.
// What they do not prove: the general case (TestModelControlPlane does).
// Skips unless FLAME_TEST_PG_URL is set.
package control_test

import (
	"context"
	"testing"
	"time"

	"github.com/nickstrad/flamethrower/internal/domain"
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
