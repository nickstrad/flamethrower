// Story: an attempt's lease ran out, and only then does its agent report that the
// command had failed.
//
// What these tests prove (D30, PLAN.md sections 2.2 and 13.1; I1: states move only along
// section 2.2's edges, and LOST has no edge to FAILED; I3: charged once): a failure
// reported through Complete for an attempt that is already LOST leaves it LOST. If the
// loss was not charged yet (the reaper marked it and has not settled it), Complete charges
// it once, as the loss, and a later reaper tick charges nothing more; if it was charged
// already, nothing is charged. Either way the reported reason and exit code are kept on
// the attempt as detail next to the reason it was lost for, a repeated Complete adds
// nothing, and Complete still answers. A late success is unaffected (D11: LOST ->
// SUCCEEDED stays).
// How they probe: one call at a time on the real Service and Postgres with the injected
// clock; the unsettled case calls the store's ExpireLeases directly, which is the reaper's
// first step without its loss path.
// What they do not prove: the general case (TestModelControlPlane models it and its
// safety check refuses any LOST -> FAILED edge).
// Skips unless FLAME_TEST_PG_URL is set.
package control_test

import (
	"context"
	"testing"
	"time"

	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/pgstore/pgstoretest"
)

// Pins: D30, I1, I3.
func TestLateFailureLeavesALostAttemptLost_D30(t *testing.T) {
	pgURL := pgstoretest.URL(t)
	for _, settled := range []bool{false, true} {
		name := map[bool]string{false: "loss not charged yet", true: "loss already charged"}[settled]
		t.Run(name, func(t *testing.T) {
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
			e.clock.Advance(e.cfg.Limits.Lease)
			if settled {
				// The reaper found the lease expired with no outcome and charged the loss.
				if err := e.svc.ReaperTick(ctx); err != nil {
					t.Fatalf("ReaperTick: %v", err)
				}
			} else if lost, err := e.pg.ExpireLeases(ctx, e.clock.Now(), 10); err != nil || len(lost) != 1 {
				t.Fatalf("ExpireLeases: %d attempts, %v", len(lost), err)
			}
			// Now the agent's failure arrives.
			e.writeOutcome(t, ctx, job, a, n, false)
			for i := range 2 {
				ans, err := e.svc.Complete(ctx, a)
				if err != nil || !ans.Recorded {
					t.Fatalf("Complete %d: %+v, %v", i, ans, err)
				}
				att, err := e.pg.GetAttempt(ctx, a)
				if err != nil || att.State != domain.AttemptLost || !att.Settled {
					t.Fatalf("Complete %d: attempt is %s settled %v (%v); want LOST and settled: a late failure does not make it FAILED (D30)",
						i, att.State, att.Settled, err)
				}
				if want := "lease_expired; reported " + domain.ReasonExitNonzero; att.Reason != want {
					t.Fatalf("Complete %d: attempt reason %q; want %q (the loss, then the report, once)", i, att.Reason, want)
				}
				if att.ExitCode == nil || *att.ExitCode != 1 {
					t.Fatalf("Complete %d: attempt exit code %v; want the reported 1", i, att.ExitCode)
				}
				row, err := e.pg.GetJob(ctx, job)
				if err != nil || row.Charged != 1 || row.State != domain.JobPending || row.Executions != 1 {
					t.Fatalf("Complete %d: job is %s charged %d executions %d (%v); want PENDING, charged once, one execution (I3, I8)",
						i, row.State, row.Charged, row.Executions, err)
				}
				if err := e.svc.ReaperTick(ctx); err != nil {
					t.Fatalf("ReaperTick: %v", err)
				}
			}
			if uns, err := e.pg.UnsettledLost(ctx, 10); err != nil || len(uns) != 0 {
				t.Fatalf("UnsettledLost = %d attempts, %v; want none", len(uns), err)
			}
		})
	}
}

// The last budgeted attempt: the late failure spends the budget, so Complete decides the
// job FAILED in the same call and the result carries the reported exit code.
func TestLateFailureOnTheLastAttemptDecides_D30(t *testing.T) {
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
	e.clock.Advance(e.cfg.Limits.Lease)
	if lost, err := e.pg.ExpireLeases(ctx, e.clock.Now(), 10); err != nil || len(lost) != 1 {
		t.Fatalf("ExpireLeases: %d attempts, %v", len(lost), err)
	}
	e.writeOutcome(t, ctx, job, a, n, false)
	ans, err := e.svc.Complete(ctx, a)
	if err != nil || ans.Result == nil || ans.Result.State != domain.JobFailed || ans.Result.Reason != domain.ReasonAttemptsExhausted {
		t.Fatalf("Complete: %+v, %v; want the job decided FAILED attempts_exhausted", ans, err)
	}
	if ans.Result.ExitCode == nil || *ans.Result.ExitCode != 1 || ans.Result.ChargedAttempts != 1 {
		t.Fatalf("result exit code %v, charged %d; want the reported exit code 1 and one charge", ans.Result.ExitCode, ans.Result.ChargedAttempts)
	}
	if att, err := e.pg.GetAttempt(ctx, a); err != nil || att.State != domain.AttemptLost {
		t.Fatalf("attempt is %s (%v); want LOST (D30)", att.State, err)
	}
}
