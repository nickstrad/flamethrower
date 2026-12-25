// Story: Astra's review of the rulings build found four orders the first tests had not
// tried: a Complete that straddles its attempt's expiry, a late failure for an attempt
// whose loss reason is the agent's own free text, and a node that vanishes in the middle
// of a drain and then comes back, by either door.
//
// What these tests prove:
//   - D30, the completion counters (I3: charged once, and counted once, as what it was
//     settled as). A Complete of a failure outcome that read its attempt live, and found
//     it LOST by the time it settled it, counts one `lost` and no `exit_nonzero`; with the
//     reaper's loss path settling the same attempt at the same moment the total is still
//     one `lost`, whichever of the two gets the job row first.
//   - D30, the detail. The reported reason is appended once to the reason the attempt was
//     lost for and the exit code is kept, whatever that loss reason says: a stopped
//     reason is the agent's free text and may itself contain "; reported ". Repeating
//     Complete adds nothing.
//   - D27, a drain outlives the session it was asked of. A node drained while ACTIVE that
//     then vanishes (the reaper ends its session: LOST, with the drain kept and listed as
//     pending) starts DRAINING when it registers again; so does a restarted agent that
//     supersedes its DRAINING session before the reaper runs. Either way the new session
//     gets the drain grace from its Register, is granted nothing (I6), hears `draining`
//     on its heartbeat and can deregister (LEFT, no mark), after which an ordinary start
//     is ACTIVE again. An evict of the vanished node still drops the drain.
//
// How they probe: one call at a time on the real Service, real Postgres and the
// in-memory store with the injected clock; the straddle holds Complete (and the reaper)
// at the outcome GET with an I/O barrier and moves the clock in between.
// What they do not prove: the general case (TestModelControlPlane models the vanish and
// the takeover of a draining node and requires both in its coverage), or the agent's side
// of a drain (internal/agentprop).
// Skips unless FLAME_TEST_PG_URL is set.
package control_test

import (
	"context"
	"testing"
	"time"

	"github.com/nickstrad/flamethrower/internal/control"
	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/objstore"
	"github.com/nickstrad/flamethrower/internal/pgstore/pgstoretest"
)

// oneGrant submits a job with three attempts and grants it to a new node.
func oneGrant(t *testing.T, ctx context.Context, e *env) (node, domain.JobID, domain.AttemptID) {
	t.Helper()
	job := domain.NewJobID()
	if _, err := e.svc.Submit(ctx, job, request(0, 3)); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	n := e.register(t, ctx)
	gs, err := e.svc.Claim(ctx, n.sid, domain.NewClaimID(), nodeFree)
	if err != nil || len(gs) != 1 {
		t.Fatalf("Claim: %d grants, %v", len(gs), err)
	}
	return n, job, gs[0].AttemptID
}

// Pins: D30, I3. Review finding 2.
func TestCompleteThatCrossesExpiryCountsALoss_D30(t *testing.T) {
	pgURL := pgstoretest.URL(t)
	for _, c := range []struct {
		name   string
		reaper bool // the whole reaper tick (its loss path settles too), not only the expiry
	}{{"the reaper expired the lease", false}, {"the reaper's loss path settles at the same time", true}} {
		t.Run(c.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			e := newEnv(t, pgURL, memoryBackend)
			n, job, a := oneGrant(t, ctx, e)
			e.writeOutcome(t, ctx, job, a, n, false)
			held := e.fault.Hold(objstore.OpGet, objstore.Before, objstore.KeyIs(domain.OutcomeKey(job, a).String()))
			defer held.Release()
			done := make(chan error, 2)
			go func() { _, err := e.svc.Complete(ctx, a); done <- err }()
			if err := held.WaitArrived(ctx, 1); err != nil {
				t.Fatalf("Complete never reached the outcome GET: %v", err)
			}
			// Complete has read the attempt (live) and waits for its outcome. The lease
			// runs out meanwhile.
			e.clock.Advance(e.cfg.Limits.Lease)
			calls := 1
			if c.reaper {
				calls = 2
				go func() { done <- e.svc.ReaperTick(ctx) }()
				if err := held.WaitArrived(ctx, 2); err != nil {
					t.Fatalf("the reaper's loss path never reached the outcome GET: %v", err)
				}
			} else if lost, err := e.pg.ExpireLeases(ctx, e.clock.Now(), 10); err != nil || len(lost) != 1 {
				t.Fatalf("ExpireLeases: %d attempts, %v", len(lost), err)
			}
			held.Release()
			for range calls {
				if err := <-done; err != nil {
					t.Fatalf("a held call returned %v", err)
				}
			}
			att, err := e.pg.GetAttempt(ctx, a)
			if err != nil || att.State != domain.AttemptLost || !att.Settled {
				t.Fatalf("attempt is %s settled %v (%v); want LOST and settled (D30)", att.State, att.Settled, err)
			}
			row, err := e.pg.GetJob(ctx, job)
			if err != nil || row.Charged != 1 || row.State != domain.JobPending {
				t.Fatalf("job is %s charged %d (%v); want PENDING, charged once (I3)", row.State, row.Charged, err)
			}
			snap, err := e.svc.Snapshot(ctx)
			if err != nil {
				t.Fatalf("Snapshot: %v", err)
			}
			if snap.Completions["lost"] != 1 || snap.Completions[domain.ReasonExitNonzero] != 0 {
				t.Fatalf("completions lost=%d %s=%d; want one loss and nothing else: the attempt was settled LOST, and the "+
					"counter follows what the settling transaction found, not what Complete read before its outcome GET",
					snap.Completions["lost"], domain.ReasonExitNonzero, snap.Completions[domain.ReasonExitNonzero])
			}
		})
	}
}

// Pins: D30. Review finding 3: the replay marker is not a substring of the reason.
func TestLateFailureDetailDoesNotDependOnTheLossReason_D30(t *testing.T) {
	pgURL := pgstoretest.URL(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	e := newEnv(t, pgURL, memoryBackend)
	n, job, a := oneGrant(t, ctx, e)
	// A stopped heartbeat's reason is free text on the wire; this one contains the words
	// the first build used as its marker.
	const stop = "disk error; reported by runner"
	if _, err := e.svc.Heartbeat(ctx, control.HeartbeatReq{SessionID: n.sid, Seq: 1,
		Stopped: []control.StoppedAttempt{{AttemptID: a, Reason: stop}}}); err != nil {
		t.Fatalf("Heartbeat: %v", err)
	}
	e.writeOutcome(t, ctx, job, a, n, false)
	for i := range 3 {
		if _, err := e.svc.Complete(ctx, a); err != nil {
			t.Fatalf("Complete %d: %v", i, err)
		}
		att, err := e.pg.GetAttempt(ctx, a)
		if err != nil {
			t.Fatalf("GetAttempt: %v", err)
		}
		want := "stopped:" + stop + "; reported " + domain.ReasonExitNonzero
		if att.State != domain.AttemptLost || att.Reason != want || att.ExitCode == nil || *att.ExitCode != 1 {
			t.Fatalf("Complete %d: attempt is %s, reason %q, exit code %v; want LOST, %q (the loss reason kept whole, the "+
				"report appended once) and the reported exit code 1", i, att.State, att.Reason, att.ExitCode, want)
		}
		row, err := e.pg.GetJob(ctx, job)
		if err != nil || row.Charged != 1 {
			t.Fatalf("Complete %d: job charged %d (%v); want once", i, row.Charged, err)
		}
	}
}

// returnsDraining checks a node that came back with session back: DRAINING with the
// drain grace from now, no mark, no grants, told to drain, and able to leave.
func returnsDraining(t *testing.T, ctx context.Context, e *env, ans control.RegisterAnswer, back node, how string) {
	t.Helper()
	if ans.Node.State != control.NodeDraining {
		t.Fatalf("%s: the node registered %s; want DRAINING: the operator's drain does not end with the session it was asked of (D27)",
			how, ans.Node.State)
	}
	if want := e.clock.Now().Add(e.cfg.DrainGrace); ans.Node.DrainDeadline == nil || !ans.Node.DrainDeadline.Equal(want) {
		t.Fatalf("%s: drain deadline %v; want %v, the drain grace from this Register", how, ans.Node.DrainDeadline, want)
	}
	if ans.Node.DrainRequested {
		t.Fatalf("%s: the returned node still carries the drain mark; Register spends it", how)
	}
	gs, err := e.svc.Claim(ctx, back.sid, domain.NewClaimID(), nodeFree)
	if err != nil || len(gs) != 0 {
		t.Fatalf("%s: Claim by the returned node: %d grants, %v; want none (I6)", how, len(gs), err)
	}
	hb, err := e.svc.Heartbeat(ctx, control.HeartbeatReq{SessionID: back.sid, Seq: 1})
	if err != nil || !hb.Draining || hb.DrainIn <= 0 {
		t.Fatalf("%s: first heartbeat of the returned node: %+v, %v; want draining with time left", how, hb, err)
	}
	if err := e.svc.Deregister(ctx, back.sid); err != nil {
		t.Fatalf("%s: Deregister: %v", how, err)
	}
	if st := nodeState(t, ctx, e, back.id); st != control.NodeLeft {
		t.Fatalf("%s: node is %s after Deregister; want LEFT", how, st)
	}
	// The drain is done. A later start of the node is an ordinary one.
	again := node{id: back.id, sid: domain.NewSessionID()}
	if ans, err := e.svc.Register(ctx, registerInput(again)); err != nil || ans.Node.State != control.NodeActive {
		t.Fatalf("%s: Register after the node left: %s, %v; want ACTIVE", how, ans.Node.State, err)
	}
}

// Pins: D27, I6. Review finding 6, the first return path: the reaper ended the session.
func TestDrainingNodeThatVanishesReturnsDraining_D27(t *testing.T) {
	pgURL := pgstoretest.URL(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	e := newEnvWith(t, pgURL, memoryBackend, func(c *control.Config) { c.Limits.SessionTTL = 10 * time.Second })
	n, job, a := oneGrant(t, ctx, e)
	if ans, err := e.svc.Drain(ctx, n.id); err != nil || ans.Found != control.NodeActive || ans.Pending {
		t.Fatalf("Drain: %+v, %v; want found ACTIVE, not pending", ans, err)
	}
	e.clock.Advance(e.cfg.Limits.SessionTTL)
	if err := e.svc.ReaperTick(ctx); err != nil {
		t.Fatalf("ReaperTick: %v", err)
	}
	row := nodeRowOf(t, ctx, e, n.id)
	if row.State != control.NodeLost || !row.DrainRequested {
		t.Fatalf("after the session TTL the node is %s, drain mark %v; want LOST with the drain kept (D27)", row.State, row.DrainRequested)
	}
	// The attempt it held went through the loss path, as for any vanished node.
	if att, err := e.pg.GetAttempt(ctx, a); err != nil || att.State != domain.AttemptLost || !att.Settled {
		t.Fatalf("the vanished node's attempt is %s settled %v (%v); want LOST and settled", att.State, att.Settled, err)
	}
	if j, err := e.pg.GetJob(ctx, job); err != nil || j.State != domain.JobPending || j.Charged != 1 {
		t.Fatalf("job is %s charged %d (%v); want PENDING, charged once", j.State, j.Charged, err)
	}
	// A drain asked again of the LOST node finds the drain already pending.
	if ans, err := e.svc.Drain(ctx, n.id); err != nil || ans.Found != control.NodeLost || !ans.Pending {
		t.Fatalf("Drain of the vanished node: %+v, %v; want found LOST, pending", ans, err)
	}
	back := node{id: n.id, sid: domain.NewSessionID()}
	in := registerInput(back)
	in.Supersedes = &n.sid // what a restarted agent sends; it names no live session and is ignored
	ans, err := e.svc.Register(ctx, in)
	if err != nil {
		t.Fatalf("Register of the returning node: %v", err)
	}
	returnsDraining(t, ctx, e, ans, back, "after the reaper ended the session")
}

// Pins: D27, I6. Review finding 6, the second return path: a restarted agent supersedes
// its DRAINING session before the reaper has run.
func TestTakeoverOfADrainingSessionStaysDraining_D27(t *testing.T) {
	pgURL := pgstoretest.URL(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	e := newEnv(t, pgURL, memoryBackend)
	n, job, a := oneGrant(t, ctx, e)
	if _, err := e.svc.Drain(ctx, n.id); err != nil {
		t.Fatalf("Drain: %v", err)
	}
	// Part of the grace has gone by when the agent restarts: the new session gets a
	// whole one, like any session that starts DRAINING.
	e.clock.Advance(e.cfg.DrainGrace / 2)
	back := node{id: n.id, sid: domain.NewSessionID()}
	in := registerInput(back)
	in.Supersedes = &n.sid
	ans, err := e.svc.Register(ctx, in)
	if err != nil {
		t.Fatalf("Register superseding the draining session: %v", err)
	}
	if att, err := e.pg.GetAttempt(ctx, a); err != nil || att.State != domain.AttemptLost || !att.Settled {
		t.Fatalf("the superseded session's attempt is %s settled %v (%v); want LOST and settled", att.State, att.Settled, err)
	}
	if j, err := e.pg.GetJob(ctx, job); err != nil || j.State != domain.JobPending {
		t.Fatalf("job is %s (%v); want PENDING again", j.State, err)
	}
	returnsDraining(t, ctx, e, ans, back, "after a takeover of the draining session")
}

// Pins: D27. Evict stays the override for a drain kept across a vanish, as for one asked
// of a LOST node.
func TestEvictDropsADrainKeptAcrossAVanish_D27(t *testing.T) {
	pgURL := pgstoretest.URL(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	e := newEnvWith(t, pgURL, memoryBackend, func(c *control.Config) { c.Limits.SessionTTL = 10 * time.Second })
	n := e.register(t, ctx)
	if _, err := e.svc.Drain(ctx, n.id); err != nil {
		t.Fatalf("Drain: %v", err)
	}
	e.clock.Advance(e.cfg.Limits.SessionTTL)
	if err := e.svc.ReaperTick(ctx); err != nil {
		t.Fatalf("ReaperTick: %v", err)
	}
	if row := nodeRowOf(t, ctx, e, n.id); row.State != control.NodeLost || !row.DrainRequested {
		t.Fatalf("node is %s, drain mark %v; want LOST with the drain kept", row.State, row.DrainRequested)
	}
	if err := e.svc.Evict(ctx, n.id); err != nil {
		t.Fatalf("Evict: %v", err)
	}
	if row := nodeRowOf(t, ctx, e, n.id); row.State != control.NodeLeft || row.DrainRequested {
		t.Fatalf("after the evict the node is %s, drain mark %v; want LEFT, no mark", row.State, row.DrainRequested)
	}
	back := node{id: n.id, sid: domain.NewSessionID()}
	if ans, err := e.svc.Register(ctx, registerInput(back)); err != nil || ans.Node.State != control.NodeActive {
		t.Fatalf("Register after the evict: %s, %v; want ACTIVE", ans.Node.State, err)
	}
}

func nodeRowOf(t *testing.T, ctx context.Context, e *env, id domain.NodeID) control.NodeRow {
	t.Helper()
	nodes, err := e.pg.ListNodes(ctx)
	if err != nil {
		t.Fatalf("ListNodes: %v", err)
	}
	for _, n := range nodes {
		if n.NodeID == id {
			return n
		}
	}
	t.Fatalf("node %s is not listed", id)
	return control.NodeRow{}
}
