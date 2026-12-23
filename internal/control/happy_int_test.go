// Story: one job goes through the whole control plane, one call at a time.
//
// What these tests prove: on real Postgres and a real object store (in-memory, and
// SeaweedFS under make test-int), submit → register → claim → the agent's signed uploads
// → Complete publishes a SUCCEEDED result.json whose winner's outcome.json says success
// and whose output.tar hashes to the outcome's digest (I4, I13); the row agrees with the
// bucket byte for byte; and every mutating call replays to the same answer by its ID
// (I8): a resent submit returns the stored spec, a repeated register the same node, a
// repeated claim_id the same grants and no new attempt row, a repeated Complete the same
// result, a cancel after the decision the published result, and a second signed
// create-if-absent PUT of outcome.json is refused.
// How they probe: the scripted path, no VM: the test plays the agent, writing output.tar
// and outcome.json through the signed URLs Uploads returns, as internal/agent does.
// What they do not prove: anything concurrent (the *_family_int_test.go files do that),
// the HTTP layer, or the runner. Skips unless FLAME_TEST_PG_URL is set; the SeaweedFS
// variant also needs FLAME_TEST_S3_ENDPOINT.
package control_test

import (
	"bytes"
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/nickstrad/flamethrower/internal/domain"
)

// Pins: I4, I8, I13 (sequential happy path).
func TestHappyPathIntegration(t *testing.T) {
	eachBackend(t, func(t *testing.T, pgURL string, b backend) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		e := newEnv(t, pgURL, b)
		job := domain.NewJobID()

		spec, err := e.svc.Submit(ctx, job, request(1, 3))
		if err != nil {
			t.Fatalf("Submit: %v", err)
		}
		if e.imageGen(spec.Image) != "m1" {
			t.Fatalf("spec pinned %q, want m1", e.imageGen(spec.Image))
		}
		again, err := e.svc.Submit(ctx, job, request(1, 3))
		if err != nil || !bytes.Equal(domain.Encode(again), domain.Encode(spec)) {
			t.Fatalf("resubmit = %v, %v; want the stored spec", err, again.JobID)
		}

		n := e.register(t, ctx)
		ans2, err := e.svc.Register(ctx, registerInput(n))
		if err != nil || ans2.Node.NodeID != n.id || ans2.Node.SessionID == nil || *ans2.Node.SessionID != n.sid {
			t.Fatalf("repeated Register = %+v, %v; want the same node and session", ans2.Node, err)
		}

		cid := domain.NewClaimID()
		grants, err := e.svc.Claim(ctx, n.sid, cid, nodeFree)
		if err != nil || len(grants) != 1 || grants[0].Spec.JobID != job {
			t.Fatalf("Claim = %d grants, %v; want one grant of %s", len(grants), err, job)
		}
		g := grants[0]
		if len(g.Blobs) != 2 { // kernel and rootfs, no inputs
			t.Fatalf("grant has %d blob URLs, want 2", len(g.Blobs))
		}
		replay, err := e.svc.Claim(ctx, n.sid, cid, nodeFree)
		if err != nil || len(replay) != 1 || replay[0].AttemptID != g.AttemptID {
			t.Fatalf("Claim replay = %d grants, %v; want the same grant %s", len(replay), err, g.AttemptID)
		}
		atts, err := e.pg.JobAttempts(ctx, job)
		if err != nil || len(atts) != 1 {
			t.Fatalf("attempt rows after claim replay = %d, %v; want 1", len(atts), err)
		}
		if more, err := e.svc.Claim(ctx, n.sid, domain.NewClaimID(), nodeFree); err != nil || len(more) != 0 {
			t.Fatalf("second claim = %d grants, %v; want none (one live attempt per job, I2)", len(more), err)
		}

		hb, err := e.svc.Heartbeat(ctx, hbReq(n, 1, g.AttemptID, true))
		if err != nil || !hb.Accepted || len(hb.Stop) != 0 {
			t.Fatalf("Heartbeat = %+v, %v; want accepted, nothing to stop", hb, err)
		}

		// The agent uploads output.tar, then outcome.json, through signed URLs.
		urls, err := e.svc.Uploads(ctx, n.sid, g.AttemptID, []string{"output.tar", "outcome.json"})
		if err != nil {
			t.Fatalf("Uploads: %v", err)
		}
		out := outputFor(g.AttemptID)
		oc := domain.Encode(outcomeFor(job, g.AttemptID, n, true))
		for _, up := range []struct {
			name string
			body []byte
		}{{"output.tar", out}, {"outcome.json", oc}} {
			code, err := signedPut(ctx, urls[up.name], up.body)
			if err != nil || code != http.StatusOK {
				t.Fatalf("signed PUT %s = %d, %v; want 200", up.name, code, err)
			}
		}
		if code, err := signedPut(ctx, urls["outcome.json"], []byte("{}")); err != nil || code != http.StatusPreconditionFailed {
			t.Fatalf("second signed PUT of outcome.json = %d, %v; want 412", code, err)
		}

		ca, err := e.svc.Complete(ctx, g.AttemptID)
		if err != nil || !ca.Recorded || ca.Result == nil {
			t.Fatalf("Complete = %+v, %v; want recorded with a result", ca, err)
		}
		res := *ca.Result
		if res.State != domain.JobSucceeded || res.WinningAttempt == nil || *res.WinningAttempt != g.AttemptID {
			t.Fatalf("result = %+v; want SUCCEEDED won by %s", res, g.AttemptID)
		}
		published := readStable(t, ctx, e.raw, domain.ResultKey(job).String(), 3)
		if !bytes.Equal(published, domain.Encode(res)) {
			t.Fatalf("result.json = %q, Complete answered %q", published, domain.Encode(res))
		}
		if res.OutputDigest == nil || *res.OutputDigest != domain.DigestOf(out) {
			t.Fatalf("result output digest %v, want %v", res.OutputDigest, domain.DigestOf(out))
		}
		stored := readStable(t, ctx, e.raw, domain.OutputKey(job, g.AttemptID).String(), 1)
		if domain.DigestOf(stored) != *res.OutputDigest {
			t.Fatalf("output.tar does not hash to the result's digest (I13)")
		}

		row, err := e.pg.GetJob(ctx, job)
		if err != nil || row.State != domain.JobSucceeded || !bytes.Equal(row.Decision, published) {
			t.Fatalf("row = %s, decision %q, %v; want SUCCEEDED with the published bytes", row.State, row.Decision, err)
		}

		ca2, err := e.svc.Complete(ctx, g.AttemptID)
		if err != nil || ca2.Result == nil || !bytes.Equal(domain.Encode(*ca2.Result), published) {
			t.Fatalf("repeated Complete = %+v, %v; want the published result", ca2, err)
		}
		cr, err := e.svc.Cancel(ctx, job)
		if err != nil || !bytes.Equal(domain.Encode(cr), published) {
			t.Fatalf("Cancel after success = %+v, %v; want the published SUCCEEDED result", cr, err)
		}
		ru, err := e.svc.Result(ctx, job)
		if err != nil || ru.Output == nil || ru.Outcome == nil || !bytes.Equal(domain.Encode(ru.Result), published) {
			t.Fatalf("Result = %+v, %v; want the published result with output and outcome URLs", ru, err)
		}
		if keys := listKeys(t, ctx, e.raw, domain.JobPrefix(job)); len(keys) != 4 {
			// spec.json, result.json, the attempt's outcome.json and output.tar.
			t.Fatalf("objects under the job = %v, want 4", keys)
		}
	})
}
