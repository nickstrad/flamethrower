// Story: the database is a cache of the bucket. Whatever state jobs were left in —
// pending, succeeded after a failed attempt, failed, lost mid-run with no objects,
// cancelled — dropping Postgres and running Rebuild on an empty schema yields exactly the
// PLAN.md section 3.2 projection of the bucket (I10), and a second Rebuild changes
// nothing. Offline GC never deletes a spec, a result, an image manifest, a winning
// attempt's files, the final attempt a failed result names (D41), or a blob a spec or
// manifest reaches (I14), and the maintenance lock keeps a destructive GC and a serving
// flamed apart. A failed result names its final charged attempt with that attempt's
// reason and exit code (D41).
// How: rapid draws a history per job, driven through the real Service on real Postgres
// and the in-memory store with the fake agent; the expected projection is computed here
// from the bucket alone, not from the old database. What it does not prove: rebuild on
// SeaweedFS (demo-s7 does that with the real binaries).
package control_test

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"pgregory.net/rapid"

	"github.com/nickstrad/flamethrower/internal/control"
	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/objstore"
	"github.com/nickstrad/flamethrower/internal/pgstore/pgstoretest"
)

type projRow struct {
	state, reason, winner string
	exit                  string
	decided               time.Time
	decision              []byte
	reqSHA                string
	accepted              time.Time
}

func projection(rows []control.JobRow) map[domain.JobID]projRow {
	m := map[domain.JobID]projRow{}
	for _, r := range rows {
		ex := ""
		if r.ExitCode != nil {
			ex = fmt.Sprint(*r.ExitCode)
		}
		var dec time.Time
		if r.DecidedAt != nil {
			dec = r.DecidedAt.UTC().Truncate(time.Microsecond)
		}
		m[r.JobID] = projRow{state: string(r.State), reason: r.Reason, winner: r.Winner, exit: ex, decided: dec,
			decision: r.Decision, reqSHA: r.RequestSHA256, accepted: r.AcceptedAt.UTC().Truncate(time.Microsecond)}
	}
	return m
}

// expectedFromBucket computes the projection from the bucket alone.
func expectedFromBucket(t pgstoretest.T, ctx context.Context, st objstore.Store) map[domain.JobID]projRow {
	m := map[domain.JobID]projRow{}
	for _, k := range listKeys(t, ctx, st, "jobs/") {
		pk, err := domain.ParseKey(k)
		if err != nil || pk.Kind != domain.KeySpec {
			continue
		}
		b, _, err := st.Get(ctx, k, domain.MaxSpecBytes)
		if err != nil {
			t.Fatalf("get %s: %v", k, err)
		}
		sp, err := domain.DecodeSpec(b)
		if err != nil {
			t.Fatalf("decode %s: %v", k, err)
		}
		row := projRow{state: string(domain.JobPending), reqSHA: sp.RequestSHA256, accepted: sp.AcceptedAt.UTC().Truncate(time.Microsecond)}
		if rb, _, err := st.Get(ctx, domain.ResultKey(pk.Job).String(), 1<<20); err == nil {
			r, err := domain.DecodeResult(rb)
			if err != nil {
				t.Fatalf("decode result: %v", err)
			}
			row.state, row.reason, row.decision = string(r.State), r.Reason, rb
			row.decided = r.DecidedAt.UTC().Truncate(time.Microsecond)
			if r.WinningAttempt != nil {
				row.winner = r.WinningAttempt.String()
			}
			if r.ExitCode != nil {
				row.exit = fmt.Sprint(*r.ExitCode)
			}
		}
		m[pk.Job] = row
	}
	return m
}

func allRows(t pgstoretest.T, ctx context.Context, svc *control.Service) []control.JobRow {
	rows, err := svc.ListJobs(ctx, "", 1000)
	if err != nil {
		t.Fatalf("ListJobs: %v", err)
	}
	return rows
}

const (
	fatePending = iota
	fateSucceed
	fateFailThenSucceed
	fateFail
	fateLostNoObjects
	fateCancelRunning
	fateCount
)

func TestRebuildAndGCProperty_I10_I14(t *testing.T) {
	url := pgstoretest.URL(t)
	rapid.Check(t, func(t *rapid.T) {
		rebuildGCCase(t, url, rapid.SliceOfN(rapid.IntRange(0, fateCount-1), 1, 6).Draw(t, "fates"))
	})
}

// Regression: rapid seed 9700381385910583831 drew fates [5 5 5 5 1]. The driver used to
// cancel a running attempt and never stop it, so four cancelled attempts kept their
// reservations on the test node's four vCPUs and the fifth Claim got nothing (a driver
// defect: a cancelled attempt keeps its reservation until the agent reports it stopped
// or its lease lapses, PLAN.md section 2.3). The gate also reruns the property with that
// seed.
func TestRebuildAndGCProperty_I10_I14_Seed9700381385910583831(t *testing.T) {
	rebuildGCCase(t, pgstoretest.URL(t), []int{fateCancelRunning, fateCancelRunning, fateCancelRunning, fateCancelRunning, fateSucceed})
}

// rebuildGCCase runs one history of the property: one job per fate.
func rebuildGCCase(t pgstoretest.T, url string, fates []int) {
	b := memoryBackend
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	e := newEnv(t, url, b)
	n := e.register(t, ctx)
	var seq int64
	claimOne := func() domain.AttemptID {
		gs, err := e.svc.Claim(ctx, n.sid, domain.NewClaimID(), nodeFree)
		if err != nil || len(gs) != 1 {
			t.Fatalf("Claim: %d grants, %v", len(gs), err)
		}
		return gs[0].AttemptID
	}
	var pending []int
	finals := map[domain.JobID]domain.AttemptID{} // fateFail: the attempt the result must name
	for i, f := range fates {
		if f == fatePending {
			pending = append(pending, i)
			continue
		}
		id := domain.NewJobID()
		max := 1
		if f == fateFailThenSucceed || f == fateLostNoObjects {
			max = 2
		}
		if _, err := e.svc.Submit(ctx, id, request(i, max)); err != nil {
			t.Fatalf("Submit: %v", err)
		}
		a := claimOne()
		switch f {
		case fateSucceed:
			e.writeOutcome(t, ctx, id, a, n, true)
			mustComplete(t, ctx, e, a)
		case fateFailThenSucceed:
			e.writeOutcome(t, ctx, id, a, n, false)
			mustComplete(t, ctx, e, a)
			a2 := claimOne()
			e.writeOutcome(t, ctx, id, a2, n, true)
			mustComplete(t, ctx, e, a2)
		case fateFail:
			e.writeOutcome(t, ctx, id, a, n, false)
			mustComplete(t, ctx, e, a)
			finals[id] = a
		case fateLostNoObjects:
			// The lease lapses with nothing uploaded; the job goes back to PENDING and
			// its second attempt succeeds.
			e.clock.Advance(e.cfg.Limits.Lease + time.Second)
			if err := e.svc.ReaperTick(ctx); err != nil {
				t.Fatalf("ReaperTick: %v", err)
			}
			a2 := claimOne()
			e.writeOutcome(t, ctx, id, a2, n, true)
			mustComplete(t, ctx, e, a2)
		case fateCancelRunning:
			if _, err := e.svc.Cancel(ctx, id); err != nil {
				t.Fatalf("Cancel: %v", err)
			}
			// The agent learns of the cancel, kills the VM and reports it stopped,
			// which frees the reservation.
			seq++
			if _, err := e.svc.Heartbeat(ctx, control.HeartbeatReq{SessionID: n.sid, Seq: seq,
				Stopped: []control.StoppedAttempt{{AttemptID: a, Reason: domain.ReasonStopped}}}); err != nil {
				t.Fatalf("Heartbeat stopped: %v", err)
			}
		}
	}
	for _, i := range pending {
		if _, err := e.svc.Submit(ctx, domain.NewJobID(), request(100+i, 1)); err != nil {
			t.Fatalf("Submit: %v", err)
		}
	}
	// An unreachable blob (an input uploaded by a submit that never happened).
	orphan := []byte("orphan input " + domain.NewJobID().String())
	if err := e.raw.Put(ctx, domain.BlobKey(domain.DigestOf(orphan)).String(), orphan); err != nil {
		t.Fatalf("put orphan: %v", err)
	}

	// Drop the database: a fresh schema, a new Service on the same bucket.
	want := expectedFromBucket(t, ctx, e.raw)
	pg2 := pgstoretest.Open(t, url)
	svc2 := control.New(pg2, objstore.ForControl{S: e.raw}, e.clock, e.cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	r1, err := svc2.Rebuild(ctx)
	if err != nil || !r1.NewEpoch || r1.Epoch == e.svc.Epoch() {
		t.Fatalf("first Rebuild: %+v, %v (want a new epoch)", r1, err)
	}
	got1 := projection(allRows(t, ctx, svc2))
	if len(got1) != len(want) {
		t.Fatalf("I10: %d rows rebuilt, bucket holds %d specs", len(got1), len(want))
	}
	for id, w := range want {
		g, ok := got1[id]
		if !ok || g.state != w.state || g.reason != w.reason || g.winner != w.winner || g.exit != w.exit ||
			!g.decided.Equal(w.decided) || !bytes.Equal(g.decision, w.decision) || g.reqSHA != w.reqSHA || !g.accepted.Equal(w.accepted) {
			t.Fatalf("I10: job %s rebuilt as %+v, projection is %+v", id, g, w)
		}
	}
	for _, r := range allRows(t, ctx, svc2) {
		if r.State == domain.JobPending && (r.Charged+r.Dispatched+r.Executions != 0) {
			t.Fatalf("I10: pending job %s has counts", r.JobID)
		}
	}
	r2, err := svc2.Rebuild(ctx)
	if err != nil || r2.NewEpoch || r2.Inserted != 0 || r2.Decided != 0 {
		t.Fatalf("I10: second Rebuild changed something: %+v, %v", r2, err)
	}
	got2 := projection(allRows(t, ctx, svc2))
	for id, g := range got1 {
		if fmt.Sprint(got2[id]) != fmt.Sprint(g) {
			t.Fatalf("I10: second Rebuild changed job %s", id)
		}
	}

	// I14: plan and run GC, then everything that must survive is still there.
	plan, err := svc2.PlanGC(ctx)
	if err != nil {
		t.Fatalf("PlanGC: %v", err)
	}
	mustKeep := map[string]bool{}
	for _, k := range listKeys(t, ctx, e.raw, "images/") {
		mustKeep[k] = true
	}
	reach := map[string]bool{}
	for id, w := range want {
		mustKeep[domain.SpecKey(id).String()] = true
		if w.decision != nil {
			mustKeep[domain.ResultKey(id).String()] = true
		}
		if w.winner != "" {
			aid, _ := domain.ParseAttemptID(w.winner)
			mustKeep[domain.OutcomeKey(id, aid).String()] = true
			mustKeep[domain.OutputKey(id, aid).String()] = true
		}
		// D41: a failed job's final attempt keeps every file it has (a failed outcome
		// here writes outcome.json only).
		if a, ok := finals[id]; ok {
			for _, k := range listKeys(t, ctx, e.raw, domain.AttemptPrefix(id, a)) {
				mustKeep[k] = true
			}
			if !mustKeep[domain.OutcomeKey(id, a).String()] {
				t.Fatalf("the failed final attempt %s has no outcome.json to keep", a)
			}
		}
		sb, _, _ := e.raw.Get(ctx, domain.SpecKey(id).String(), domain.MaxSpecBytes)
		sp, _ := domain.DecodeSpec(sb)
		for _, x := range sp.Image.Archs {
			reach[domain.BlobKey(x.Kernel).String()], reach[domain.BlobKey(x.Rootfs).String()] = true, true
		}
	}
	// m2's blobs are uploaded but m2 was never tagged: reachable only if a spec pinned it.
	for _, x := range e.m1.Archs {
		reach[domain.BlobKey(x.Kernel).String()], reach[domain.BlobKey(x.Rootfs).String()] = true, true
	}
	for k := range reach {
		mustKeep[k] = true
	}
	for _, k := range plan.Keys() {
		if mustKeep[k] {
			t.Fatalf("I14: GC planned to delete %s", k)
		}
	}
	orphanKey := domain.BlobKey(domain.DigestOf(orphan)).String()
	found := false
	for _, k := range plan.Blobs {
		found = found || k == orphanKey
	}
	if !found {
		t.Fatalf("GC missed the unreachable blob %s (plan %v)", orphanKey, plan.Blobs)
	}
	if _, err := control.RunGC(ctx, e.raw, plan, func(context.Context) error { return nil }); err != nil {
		t.Fatalf("RunGC: %v", err)
	}
	var keys []string
	for k := range mustKeep {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if _, err := e.raw.Head(ctx, k); err != nil {
			t.Fatalf("I14: %s gone after GC: %v", k, err)
		}
	}
	again, err := svc2.PlanGC(ctx)
	if err != nil || len(again.Keys()) != 0 {
		t.Fatalf("GC left %v (%v)", again.Keys(), err)
	}

	// D41: each failed result names its final charged attempt, with that attempt's own
	// reason and exit code (outcomeFor writes exit_nonzero, exit 1).
	for id, a := range finals {
		rb, _, err := e.raw.Get(ctx, domain.ResultKey(id).String(), domain.MaxResultBytes)
		if err != nil {
			t.Fatalf("read result of %s: %v", id, err)
		}
		r, err := domain.DecodeResult(rb)
		if err != nil {
			t.Fatalf("decode result of %s: %v", id, err)
		}
		if r.State != domain.JobFailed || r.FinalAttemptID == nil || *r.FinalAttemptID != a ||
			r.FinalAttemptReason != domain.ReasonExitNonzero || r.FinalAttemptExitCode == nil || *r.FinalAttemptExitCode != 1 {
			t.Fatalf("D41: failed result of %s does not name its final attempt %s with exit_nonzero, exit 1:\n%s", id, a, rb)
		}
	}
}

func mustComplete(t pgstoretest.T, ctx context.Context, e *env, a domain.AttemptID) {
	if _, err := e.svc.Complete(ctx, a); err != nil {
		t.Fatalf("Complete %s: %v", a, err)
	}
}

// The maintenance lock: a destructive GC cannot start beside a serving flamed, and a
// flamed cannot start while GC holds it (the old-blob race is refused, not raced).
func TestMaintenanceLockExcludesServe_I14(t *testing.T) {
	url := pgstoretest.URL(t)
	ctx := context.Background()
	pg := pgstoretest.Open(t, url)
	serve, err := pg.HoldServeLock(ctx)
	if err != nil {
		t.Fatalf("serve lock: %v", err)
	}
	serve2, err := pg.HoldServeLock(ctx)
	if err != nil {
		t.Fatalf("a second flamed may serve beside the first: %v", err)
	}
	if _, err := pg.HoldMaintenanceLock(ctx); err == nil {
		t.Fatal("gc --delete took the lock while flamed serves")
	}
	if err := serve.Check(ctx); err != nil {
		t.Fatalf("Check on a held serve lock: %v", err)
	}
	serve.Release()
	serve2.Release()
	gc, err := pg.HoldMaintenanceLock(ctx)
	if err != nil {
		t.Fatalf("maintenance lock with no flamed serving: %v", err)
	}
	if err := gc.Check(ctx); err != nil {
		t.Fatalf("Check on a held maintenance lock: %v", err)
	}
	if _, err := pg.HoldServeLock(ctx); err == nil {
		t.Fatal("flamed started while gc --delete holds the lock")
	}
	gc.Release()
	rel, err := pg.HoldServeLock(ctx)
	if err != nil {
		t.Fatalf("serve after gc: %v", err)
	}
	rel.Release()
}

// Fable review finding 4: the serve lock lives on one Postgres session. When that
// session ends (here pg_terminate_backend; a Postgres restart is the same), the lock is
// gone and gc --delete can take it beside a serving flamed. Check and Watch must report
// the loss, so flamed stops serving (cmd/flamed exits non-zero on it; demo-s7 checks the
// binary). Before the fix nothing ever looked at the lock again.
func TestServeLockLossIsDetected_I14(t *testing.T) {
	url := pgstoretest.URL(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	pg := pgstoretest.Open(t, url)
	serve, err := pg.HoldServeLock(ctx)
	if err != nil {
		t.Fatalf("serve lock: %v", err)
	}
	defer serve.Release()
	// A Lock's connection is not safe for concurrent use, and flamed never calls Check
	// while Watch runs, so neither does this test: Check, then Watch alone, then Check
	// once Watch has returned.
	if err := serve.Check(ctx); err != nil {
		t.Fatalf("Check before the loss: %v", err)
	}
	watched := make(chan error, 1)
	wctx, stopWatch := context.WithCancel(ctx)
	defer stopWatch()
	go func() { watched <- serve.Watch(wctx, 50*time.Millisecond) }()
	admin, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer admin.Close(ctx)
	var ok bool
	if err := admin.QueryRow(ctx, "SELECT pg_terminate_backend($1)", serve.PID()).Scan(&ok); err != nil || !ok {
		t.Fatalf("pg_terminate_backend(%d): %v, %v", serve.PID(), ok, err)
	}
	select {
	case err := <-watched:
		if err == nil {
			t.Fatal("Watch returned nil after the loss")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Watch did not report the lost lock within 10 s")
	}
	if err := serve.Check(ctx); err == nil {
		t.Fatal("Check passed after the lock's backend was terminated")
	}
	// The danger the check exists for: with the lock gone, gc --delete gets it.
	gc, err := pg.HoldMaintenanceLock(ctx)
	if err != nil {
		t.Fatalf("maintenance lock after the serve lock was lost: %v", err)
	}
	gc.Release()
}

// countingDeleter deletes nothing; it counts calls and runs onDelete before each.
type countingDeleter struct {
	n        int
	onDelete func(n int)
}

func (d *countingDeleter) Delete(_ context.Context, _ string) error {
	d.n++
	d.onDelete(d.n)
	return nil
}

// Deferred review minor A3 (Nick, 2026-12-23): `flamed gc --delete` checked its lock once,
// before deleting. If the lock's session ended during a long deletion, a flamed could
// start serving beside it while it kept deleting. RunGC now checks the lock before the
// first delete and after every GCCheckEvery deletes, and stops on a loss. Here the GC's
// lock backend is terminated in the middle of the second batch and a serving flamed takes
// the (shared) serve lock at once; the run must stop at the next check, with the rest of
// the plan undeleted. Before the fix every key was deleted.
func TestGCStopsWhenItsLockIsLostMidRun_I14(t *testing.T) {
	url := pgstoretest.URL(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	pg := pgstoretest.Open(t, url)
	lock, err := pg.HoldMaintenanceLock(ctx)
	if err != nil {
		t.Fatalf("maintenance lock: %v", err)
	}
	defer lock.Release()
	admin, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer admin.Close(ctx)
	var plan control.GCPlan
	for i := 0; i < 10*control.GCCheckEvery; i++ {
		plan.Blobs = append(plan.Blobs, fmt.Sprintf("blobs/sha256/%064d", i))
	}
	lostAt := control.GCCheckEvery + control.GCCheckEvery/2 // mid second batch
	var serving interface{ Release() }
	d := &countingDeleter{onDelete: func(n int) {
		if n != lostAt {
			return
		}
		var ok bool
		if err := admin.QueryRow(ctx, "SELECT pg_terminate_backend($1)", lock.PID()).Scan(&ok); err != nil || !ok {
			t.Errorf("pg_terminate_backend(%d): %v, %v", lock.PID(), ok, err)
			return
		}
		// The lock is gone with its session: a flamed can now start serving.
		deadline := time.Now().Add(10 * time.Second)
		for {
			l, err := pg.HoldServeLock(ctx)
			if err == nil {
				serving = l
				return
			}
			if time.Now().After(deadline) {
				t.Errorf("serve lock not obtainable after the GC lock was lost: %v", err)
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	}}
	n, err := control.RunGC(ctx, d, plan, lock.Check)
	if serving == nil {
		t.Fatal("invalid trial: no flamed took the lock mid-run")
	}
	defer serving.Release()
	if err == nil {
		t.Fatalf("RunGC deleted all %d keys after its lock was lost at delete %d", n, lostAt)
	}
	// Deletes after the loss stop at the next batch boundary, and the run reports them.
	next := (lostAt/control.GCCheckEvery + 1) * control.GCCheckEvery
	if n != next || d.n != next {
		t.Fatalf("RunGC stopped after %d deletes (deleter saw %d); want the batch boundary %d", n, d.n, next)
	}
	t.Logf("lock lost at delete %d; RunGC stopped after %d of %d: %v", lostAt, n, len(plan.Blobs), err)
}
