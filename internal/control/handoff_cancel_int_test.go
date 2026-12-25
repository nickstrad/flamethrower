// Story: an old session's reply arrives after its node was taken over, and a cancel meets
// the late success of an attempt that was lost or handed back; the replacement grant,
// the published result and the reservations stay true.
//
// What these tests prove: (1) delayed-claim handoff (PLAN.md section 2.4; I2, I6, I7,
// I8): a claim from session S1 commits its grant, its reply is held, the node is drained
// and taken over by S2 (the Register sent twice), and only then does S1's reply arrive.
// The stale grant is LOST and charged once. S2 took over a draining node, so it is
// DRAINING itself and is granted nothing (D27 as amended: a drain outlives its session);
// it deregisters, the node starts again as S3, and S3 is granted the job. S1's heartbeat,
// its claim replayed with the same claim_id, and a Release of S3's attempt are each
// fenced as superseded and change no attempt or node row; S3's heartbeat renews its own
// attempt and asks it to stop one it was never granted; the node's live reservations
// fit its capacity and the job has one live attempt. (2) Cancel against a late success
// (I4, I12, D10, D11, D19, section 2.3 eligibility), for an attempt that is LOST (expired
// by the reaper) or ABANDONED (released), in three orders: cancel first, success first,
// and both at once on real goroutines; the reply to the first result.json write is lost.
// After each call is resent once, result.json, the job row's decision and every definite
// reply hold the same bytes; a LOST attempt's success wins exactly when it came first
// (and may in the race), an ABANDONED attempt's never does; a winner's output.tar is the
// bytes its agent committed; the replacement attempt keeps its reservation, is asked to
// stop, and releases it only when its node reports it stopped.
// How they probe: one call at a time (or two, for the race) on the real Service, real
// Postgres in a fresh schema, on the in-memory store and on SeaweedFS under a fresh prefix
// (eachBackend), with objstore.Faulty holding the claim at its first signed GET after
// the grant committed and losing one result write's reply, and the injected clock.
// Expected outcomes are worked out from the section 2.3 table in the comments. Promoted
// from Sol's adversarial lane (TestSolHandoff and TestSolCancel on sol/adversarial).
// What they do not prove: the CLI's resend of a lost cancel reply (a real-process
// harness does), the HTTP layer, or crash recovery (kill-point tests do).
// Skips unless FLAME_TEST_PG_URL is set; the SeaweedFS variant also needs
// FLAME_TEST_S3_ENDPOINT (make test-int sets both).
package control_test

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/nickstrad/flamethrower/internal/control"
	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/objstore"
)

// liveOnNode sums the reservations of the live attempts on node id among rows.
func liveOnNode(rows []control.AttemptRow, id domain.NodeID) (control.Capacity, int) {
	var c control.Capacity
	n := 0
	for _, r := range rows {
		if r.Live() && r.NodeID == id {
			c.VCPUs += r.VCPUs
			c.MemMiB += r.MemMiB
			c.DiskMiB += r.DiskMiB
			n++
		}
	}
	return c, n
}

// Pins: I2, I6, I7, I8
func TestDelayedClaimAfterTakeover(t *testing.T) {
	eachBackend(t, func(t *testing.T, pgURL string, b backend) {
		e := newEnv(t, pgURL, b)
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		job := domain.NewJobID()
		if _, err := e.svc.Submit(ctx, job, request(0, 3)); err != nil {
			t.Fatal(err)
		}
		s1 := e.register(t, ctx)
		cid := domain.NewClaimID()

		// Hold S1's claim after its transaction committed the grant, while its reply is
		// being built (the first signed GET of the grant's blobs).
		bar := e.fault.Hold(objstore.OpPresignGet, objstore.After, objstore.AnyKey)
		defer bar.Release()
		var stale []control.GrantAnswer
		var claimErr error
		done := make(chan struct{})
		go func() { defer close(done); stale, claimErr = e.svc.Claim(ctx, s1.sid, cid, nodeFree) }()
		if err := bar.WaitArrived(ctx, 1); err != nil {
			t.Fatalf("the claim never reached its reply: %v", err)
		}
		held, err := e.pg.JobAttempts(ctx, job)
		if err != nil || len(held) != 1 || held[0].SessionID != s1.sid || !held[0].Live() {
			t.Fatalf("while held, want one live grant to S1: %+v, %v", held, err)
		}

		if _, err := e.svc.Drain(ctx, s1.id); err != nil {
			t.Fatal(err)
		}
		s2 := node{id: s1.id, sid: domain.NewSessionID()}
		in := registerInput(s2)
		in.Supersedes = &s1.sid
		first, err := e.svc.Register(ctx, in)
		if err != nil {
			t.Fatalf("takeover: %v", err)
		}
		again, err := e.svc.Register(ctx, in)
		if err != nil || !reflect.DeepEqual(first, again) {
			t.Fatalf("repeated takeover: %+v, %v; first %+v", again, err, first)
		}
		bar.Release()
		<-done
		// The grant committed before the takeover, so S1 still hears of it.
		if claimErr != nil || len(stale) != 1 || stale[0].AttemptID != held[0].AttemptID {
			t.Fatalf("delayed claim: %+v, %v", stale, claimErr)
		}
		old := stale[0].AttemptID
		oldRow, _ := e.pg.GetAttempt(ctx, old)
		jr, _ := e.pg.GetJob(ctx, job)
		// The takeover ran the loss path: no outcome, so LOST and charged once (D10).
		if oldRow.State != domain.AttemptLost || jr.Charged != 1 || jr.State != domain.JobPending {
			t.Fatalf("after takeover: attempt %s, job %s charged %d", oldRow.State, jr.State, jr.Charged)
		}

		// The drain did not end with S1's session (D27): the session that took over is
		// DRAINING and is granted nothing (I6), though the job is PENDING again.
		if first.Node.State != control.NodeDraining {
			t.Fatalf("the session that took over the drained node is %s; want DRAINING (D27)", first.Node.State)
		}
		if none, err := e.svc.Claim(ctx, s2.sid, domain.NewClaimID(), nodeFree); err != nil || len(none) != 0 {
			t.Fatalf("S2's claim while DRAINING: %+v, %v; want no grant (I6)", none, err)
		}
		// S2 finishes the drain and the node starts again as S3, which is granted the job.
		if err := e.svc.Deregister(ctx, s2.sid); err != nil {
			t.Fatalf("S2's deregister: %v", err)
		}
		s3 := node{id: s1.id, sid: domain.NewSessionID()}
		if ans, err := e.svc.Register(ctx, registerInput(s3)); err != nil || ans.Node.State != control.NodeActive {
			t.Fatalf("the node's next start: %s, %v; want ACTIVE", ans.Node.State, err)
		}
		cur, err := e.svc.Claim(ctx, s3.sid, domain.NewClaimID(), nodeFree)
		if err != nil || len(cur) != 1 || cur[0].AttemptID == old {
			t.Fatalf("S3's claim: %+v, %v", cur, err)
		}
		a := cur[0].AttemptID
		before, _ := e.pg.GetAttempt(ctx, a)
		oldBefore, _ := e.pg.GetAttempt(ctx, old)
		nodesBefore, _ := e.pg.ListNodes(ctx)

		_, hbErr := e.svc.Heartbeat(ctx, hbReq(s1, 999, old, true))
		_, replayErr := e.svc.Claim(ctx, s1.sid, cid, nodeFree)
		relErr := e.svc.Release(ctx, s1.sid, a)
		for what, err := range map[string]error{"S1 heartbeat": hbErr, "S1 claim replay": replayErr, "S1 release of S3's attempt": relErr} {
			if !isFenced(err, control.FenceSuperseded) {
				t.Errorf("%s: got %v, want fenced (superseded)", what, err)
			}
		}
		after, _ := e.pg.GetAttempt(ctx, a)
		oldAfter, _ := e.pg.GetAttempt(ctx, old)
		nodesAfter, _ := e.pg.ListNodes(ctx)
		if !reflect.DeepEqual(before, after) || !reflect.DeepEqual(oldBefore, oldAfter) || !reflect.DeepEqual(nodesBefore, nodesAfter) {
			t.Fatalf("a fenced call changed state:\nS3 attempt %+v\n        -> %+v\nold %+v\n -> %+v\nnodes %+v\n   -> %+v",
				before, after, oldBefore, oldAfter, nodesBefore, nodesAfter)
		}

		unknown := domain.NewAttemptID()
		hb := hbReq(s3, 1, a, true)
		hb.Holding = append(hb.Holding, unknown)
		ans, err := e.svc.Heartbeat(ctx, hb)
		if err != nil || !ans.Accepted || !slices.Contains(ans.Stop, unknown) || slices.Contains(ans.Stop, a) {
			t.Fatalf("S3 heartbeat: %+v, %v", ans, err)
		}
		if r, _ := e.pg.GetAttempt(ctx, a); r.State != domain.AttemptRunning {
			t.Fatalf("S3's attempt after its started heartbeat: %s", r.State)
		}

		rows, _ := e.pg.JobAttempts(ctx, job)
		total, live := liveOnNode(rows, s1.id)
		if live != 1 || !nodeFree.Fits(total) {
			t.Fatalf("live attempts %d reserving %+v on a node of %+v", live, total, nodeFree)
		}
	})
}

// Pins: I4, I6, I12
func TestCancelVersusLateSuccessOrders(t *testing.T) {
	eachBackend(t, func(t *testing.T, pgURL string, b backend) {
		for _, how := range []string{"lost", "abandoned"} {
			for _, order := range []string{"cancel-first", "success-first", "race"} {
				t.Run(how+"/"+order, func(t *testing.T) { cancelVersusLateSuccess(t, pgURL, b, how, order) })
			}
		}
	})
}

func cancelVersusLateSuccess(t *testing.T, pgURL string, b backend, how, order string) {
	e := newEnv(t, pgURL, b)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	job := domain.NewJobID()
	if _, err := e.svc.Submit(ctx, job, request(0, 3)); err != nil {
		t.Fatal(err)
	}
	n := e.register(t, ctx)
	gs, err := e.svc.Claim(ctx, n.sid, domain.NewClaimID(), nodeFree)
	if err != nil || len(gs) != 1 {
		t.Fatalf("claim: %d grants, %v", len(gs), err)
	}
	old := gs[0].AttemptID
	wantCharged := 0
	if how == "abandoned" {
		if err := e.svc.Release(ctx, n.sid, old); err != nil {
			t.Fatal(err)
		}
	} else {
		row, _ := e.pg.GetAttempt(ctx, old)
		e.clock.Advance(row.LeaseExpiresAt.Sub(e.clock.Now()))
		if err := e.svc.ReaperTick(ctx); err != nil {
			t.Fatal(err)
		}
		wantCharged = 1 // no outcome yet: the loss path charges it (D10)
	}
	r, _ := e.pg.GetAttempt(ctx, old)
	jr, _ := e.pg.GetJob(ctx, job)
	wantState := map[string]domain.AttemptState{"lost": domain.AttemptLost, "abandoned": domain.AttemptAbandoned}[how]
	if r.State != wantState || jr.State != domain.JobPending || jr.Charged != wantCharged {
		t.Fatalf("setup: attempt %s (want %s), job %s charged %d (want PENDING, %d)", r.State, wantState, jr.State, jr.Charged, wantCharged)
	}
	next, err := e.svc.Claim(ctx, n.sid, domain.NewClaimID(), nodeFree)
	if err != nil || len(next) != 1 {
		t.Fatalf("replacement claim: %d grants, %v", len(next), err)
	}
	replacement := next[0].AttemptID
	e.writeOutcome(t, ctx, job, old, n, true) // the old attempt's agent finishes anyway

	key := domain.ResultKey(job).String()
	e.fault.LoseResponses(objstore.OpCreateIfAbsent, objstore.KeyIs(key), 1)
	var comp control.CompleteAnswer
	var compErr, cancErr error
	var canc domain.Result
	callComplete := func() { comp, compErr = e.svc.Complete(ctx, old) }
	callCancel := func() { canc, cancErr = e.svc.Cancel(ctx, job) }
	switch order {
	case "cancel-first":
		callCancel()
		callComplete()
	case "success-first":
		callComplete()
		callCancel()
	default:
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); callComplete() }()
		go func() { defer wg.Done(); callCancel() }()
		wg.Wait()
	}
	// Exactly one call wrote result.json first or met the lost reply; that call alone got
	// an infrastructure error, and the other a definite answer. (An ABANDONED success is
	// never eligible, so its Complete writes nothing and answers Recorded=false.)
	infra := func(err error) bool { return err != nil && errors.Is(err, domain.ErrInfrastructure) }
	for what, err := range map[string]error{"complete": compErr, "cancel": cancErr} {
		if err != nil && !infra(err) {
			t.Fatalf("%s: %v", what, err)
		}
	}
	if infra(compErr) == infra(cancErr) {
		t.Fatalf("want exactly one lost reply: complete %v, cancel %v", compErr, cancErr)
	}

	// Each side resends once, as the agent and the CLI do.
	replay, err := e.svc.Cancel(ctx, job)
	if err != nil {
		t.Fatalf("cancel resent: %v", err)
	}
	comp2, err := e.svc.Complete(ctx, old)
	if err != nil {
		t.Fatalf("complete resent: %v", err)
	}
	raw := readStable(t, ctx, e.raw, key, 3)
	if raw == nil {
		t.Fatal("no result.json after both resends")
	}
	res, err := domain.DecodeResult(raw)
	if err != nil {
		t.Fatal(err)
	}
	row, _ := e.pg.GetJob(ctx, job)
	if row.State != res.State || !bytes.Equal(row.Decision, raw) || !bytes.Equal(domain.Encode(replay), raw) {
		t.Fatalf("terminal disagreement: row %s, result %s, resent cancel %s", row.State, raw, domain.Encode(replay))
	}
	for what, r := range map[string]*domain.Result{"complete": comp.Result, "complete resent": comp2.Result} {
		if r != nil && !bytes.Equal(domain.Encode(*r), raw) {
			t.Fatalf("definite %s reply %s, result.json %s", what, domain.Encode(*r), raw)
		}
	}
	if cancErr == nil && !bytes.Equal(domain.Encode(canc), raw) {
		t.Fatalf("definite cancel reply %s, result.json %s", domain.Encode(canc), raw)
	}

	// Section 2.3: an ABANDONED attempt can never win; a LOST attempt's late success is
	// eligible while the job is undecided, so it wins when it came first, and loses to a
	// cancel that came first. In the race either may win.
	switch {
	case how == "abandoned" || order == "cancel-first":
		if res.State != domain.JobCancelled {
			t.Fatalf("%s/%s: want CANCELLED, got %s", how, order, raw)
		}
	case order == "success-first":
		if res.State != domain.JobSucceeded {
			t.Fatalf("%s/%s: want SUCCEEDED, got %s", how, order, raw)
		}
	default:
		if res.State != domain.JobCancelled && res.State != domain.JobSucceeded {
			t.Fatalf("race: got %s", raw)
		}
	}
	if res.State == domain.JobSucceeded {
		if res.WinningAttempt == nil || *res.WinningAttempt != old {
			t.Fatalf("winner %v, want %s", res.WinningAttempt, old)
		}
		if out := readStable(t, ctx, e.raw, domain.OutputKey(job, old).String(), 2); !bytes.Equal(out, outputFor(old)) {
			t.Fatalf("winner's output.tar %q, committed %q", out, outputFor(old))
		}
	}
	if jr, _ := e.pg.GetJob(ctx, job); jr.Charged != wantCharged {
		t.Fatalf("charged %d after the decision, want %d (a late success is never charged)", jr.Charged, wantCharged)
	}

	// The replacement holds its reservation until its node reports it stopped.
	ar, _ := e.pg.GetAttempt(ctx, replacement)
	if !ar.Live() || !ar.StopRequested {
		t.Fatalf("replacement before stop: %+v", ar)
	}
	hb, err := e.svc.Heartbeat(ctx, hbReq(n, 1, replacement, false))
	if err != nil || !slices.Contains(hb.Stop, replacement) {
		t.Fatalf("no stop request for the replacement: %+v, %v", hb, err)
	}
	if _, err := e.svc.Heartbeat(ctx, control.HeartbeatReq{SessionID: n.sid, Seq: 2,
		Stopped: []control.StoppedAttempt{{AttemptID: replacement, Reason: "stopped"}}}); err != nil {
		t.Fatal(err)
	}
	rows, _ := e.pg.JobAttempts(ctx, job)
	if total, live := liveOnNode(rows, n.id); live != 0 || total != (control.Capacity{}) {
		t.Fatalf("after the stop: %d live attempts reserving %+v", live, total)
	}
	if again := readStable(t, ctx, e.raw, key, 2); !bytes.Equal(again, raw) {
		t.Fatalf("result.json changed after the stop: %s then %s", raw, again)
	}
}
