// Story: agents renew, claim, drain, cancel and re-register at the same instant as the
// reaper and each other, and every outcome is one some sequential order explains.
//
// What these tests prove: (1) renewal against expiry at the lease boundary (I7): a
// heartbeat naming an attempt (and a reordered second one) racing the reaper whose clock
// is at or past the lease: exactly one of renewal and expiry takes effect, never both, the
// renewed lease is never declared lost and the expired one never renewed. (2) Final
// expiry against a late success with distinct payloads (I4, I12, D11): the reaper has
// expired a max_attempts=1 job's attempt and read no outcome, the outcome then lands and
// Complete proposes success while the reaper charges and proposes failure: one result,
// success or failure, matching the charge. (3) Overlapping claims for different jobs
// (I6, D23): two to four claims with distinct claim_ids from one or two nodes: no node
// reserves past its capacity, no job is granted twice, and the grants are what some
// sequential order of the claims hands out oldest first with the head-of-line stop.
// (4) Drain against claim (I6): a node is granted work only while ACTIVE. (5) Cancel
// against late success, final expiry and renewal (I4, I12, D19), with the cancel's
// result write failing before the store or its reply lost (flamed "killed" on either
// side of it) and a restart repairing: the published result, the charge, the stop
// request and the renewal all fit one order. (6) Duplicate and reordered Register (I8,
// B4): repeats answer the same, at most one session takes the node over from each
// predecessor, refused ones are node_busy or fenced, and the superseded session's work
// goes through the loss path.
// How they probe: real goroutines call real control.Services on real Postgres (one
// schema per case); calls that must see their own time run through a second Service over
// the same schema and bucket with its own injected clock (PLAN.md D12: deciders are
// ordered by row locks, not process memory) and its own objstore.Faulty, whose barriers
// hold the reaper after its outcome read (family 2) or the cancel before its result
// write (family 5). explain (env_int_test.go) searches the orders; calls made of several
// transactions are split into steps the model orders. Case counts: 30 per family on the
// in-memory store (families 2 and 5 also run 10 on SeaweedFS); -rapid.checks=N runs N.
// What they do not prove: crash recovery at named points (kill-point tests), the HTTP
// layer, or more than one live flamed in production (v1 runs one; the second Service is
// a test device for distinct clocks).
// Skips unless FLAME_TEST_PG_URL is set; the SeaweedFS variants also need
// FLAME_TEST_S3_ENDPOINT.
package control_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/nickstrad/flamethrower/internal/control"
	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/objstore"
	"github.com/nickstrad/flamethrower/internal/pgstore/pgstoretest"
)

// peer is a second control plane over the same Postgres schema and bucket with its own
// clock and fault wrapper.
type peer struct {
	svc   *control.Service
	clock *fakeClock
	fault *objstore.Faulty
}

func (e *env) peer(t pgstoretest.T, ctx context.Context, at time.Time) *peer {
	t.Helper()
	c := &fakeClock{now: at}
	f := objstore.NewFaulty(e.raw)
	svc := control.New(e.pg, objstore.ForControl{S: f}, c, e.cfg, quietLog(), nil)
	if err := svc.Start(ctx); err != nil {
		t.Fatalf("peer Start: %v", err)
	}
	return &peer{svc: svc, clock: c, fault: f}
}

// together runs fns on their own goroutines, released at once; delays[i] (if any) holds
// call i back a little so rapid can push it later.
func together(fns []func(), delays []time.Duration) {
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i, f := range fns {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if i < len(delays) && delays[i] > 0 {
				time.Sleep(delays[i])
			}
			f()
		}()
	}
	close(start)
	wg.Wait()
}

func drawDelays(t *rapid.T, n int) []time.Duration {
	out := make([]time.Duration, n)
	for i := range out {
		out[i] = time.Duration(rapid.IntRange(0, 3).Draw(t, fmt.Sprintf("delay%d-ms", i))) * time.Millisecond / 2
	}
	return out
}

// setupRunning submits one job and claims it on a fresh node; it returns the node and
// the attempt.
func setupRunning(t *rapid.T, ctx context.Context, e *env, maxAttempts int) (domain.JobID, node, control.GrantAnswer) {
	job := domain.NewJobID()
	if _, err := e.svc.Submit(ctx, job, request(0, maxAttempts)); err != nil {
		t.Fatalf("Submit: %v", err)
	}
	n := e.register(t, ctx)
	gs, err := e.svc.Claim(ctx, n.sid, domain.NewClaimID(), nodeFree)
	if err != nil || len(gs) != 1 {
		t.Fatalf("Claim: %d grants, %v", len(gs), err)
	}
	return job, n, gs[0]
}

func isFenced(err error, reason string) bool {
	var fe *control.FencedError
	return errors.As(err, &fe) && fe.Reason == reason
}

// ---- (1) renewal against expiry ----

type renewModel struct {
	lastSeq       int64
	live          bool
	lease         time.Time
	deadline      time.Time
	charged, max  int
	renewed, lost bool
}

type hbObs struct {
	seq      int64
	now      time.Time
	accepted bool
	stop     bool
	err      error
}

// Pins: I7 (an expired lease is never renewed; a renewed one is never declared lost).
func TestRenewalVersusExpiryFamily(t *testing.T) {
	pgURL := pgstoretest.URL(t)
	newCaseBudget(30).check(t, func(rt *rapid.T) {
		maxAttempts := rapid.IntRange(1, 2).Draw(rt, "max_attempts")
		started := rapid.Bool().Draw(rt, "reported-started")
		renewOff := rapid.SampledFrom([]time.Duration{-2 * time.Second, -time.Millisecond, 0}).Draw(rt, "renew-at")
		expireOff := rapid.SampledFrom([]time.Duration{-time.Millisecond, 0, time.Millisecond, 2 * time.Second}).Draw(rt, "expire-at")
		beats := rapid.IntRange(1, 2).Draw(rt, "heartbeats")
		delays := drawDelays(rt, beats+1)
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		e := newEnv(rt, pgURL, memoryBackend)
		job, n, g := setupRunning(rt, ctx, e, maxAttempts)
		a := g.AttemptID
		if started {
			if _, err := e.svc.Heartbeat(ctx, hbReq(n, 1, a, true)); err != nil {
				rt.Fatalf("Heartbeat: %v", err)
			}
		}
		row0, _ := e.pg.GetAttempt(ctx, a)
		lease0 := row0.LeaseExpiresAt
		renewer := e.peer(rt, ctx, lease0.Add(renewOff))
		reaper := e.peer(rt, ctx, lease0.Add(expireOff))
		var seq0 int64
		if started {
			seq0 = 1
		}

		obs := make([]hbObs, beats)
		var reapErr error
		fns := []func(){func() { reapErr = reaper.svc.ReaperTick(ctx) }}
		for i := range beats {
			obs[i] = hbObs{seq: seq0 + int64(beats-i), now: renewer.clock.Now()} // the later seq is sent first
			fns = append(fns, func() {
				ans, err := renewer.svc.Heartbeat(ctx, hbReq(n, obs[i].seq, a, false))
				obs[i].accepted, obs[i].stop, obs[i].err = ans.Accepted, slices.Contains(ans.Stop, a), err
			})
		}
		together(fns, delays)
		if reapErr != nil {
			rt.Fatalf("ReaperTick: %v", reapErr)
		}
		for i, o := range obs {
			if o.err != nil {
				rt.Fatalf("heartbeat %d: %v", i, o.err)
			}
		}
		att, err := e.pg.GetAttempt(ctx, a)
		if err != nil {
			rt.Fatalf("GetAttempt: %v", err)
		}
		jr, err := e.pg.GetJob(ctx, job)
		if err != nil {
			rt.Fatalf("GetJob: %v", err)
		}
		renewedReal := att.LeaseExpiresAt.After(lease0)
		if !att.Live() && renewedReal {
			rt.Fatalf("attempt is %s with its lease renewed %v → %v: both renewal and expiry took effect (I7)", att.State, lease0, att.LeaseExpiresAt)
		}
		if att.Live() && !att.LeaseExpiresAt.After(reaper.clock.Now()) {
			rt.Fatalf("attempt still %s with lease %v at the reaper's now %v: expiry lost the race to nothing (I7)", att.State, att.LeaseExpiresAt, reaper.clock.Now())
		}

		calls := []call[renewModel]{{name: "reaper", apply: func(m renewModel) (renewModel, bool) {
			if m.live && !m.lease.After(reaper.clock.Now()) {
				m.live, m.lost = false, true
				m.charged++
			}
			return m, true
		}}}
		for i, o := range obs {
			calls = append(calls, call[renewModel]{name: fmt.Sprintf("hb(seq %d)", o.seq), apply: func(m renewModel) (renewModel, bool) {
				acc := m.lastSeq < o.seq
				if acc {
					m.lastSeq = o.seq
					if m.live && m.lease.After(o.now) {
						m.lease = o.now.Add(e.cfg.Limits.Lease)
						if m.lease.After(m.deadline) {
							m.lease = m.deadline
						}
						m.renewed = true
					}
				}
				stop := !(m.live && m.lease.After(o.now))
				return m, acc == obs[i].accepted && stop == obs[i].stop
			}})
		}
		node, _ := e.pg.CheckSession(ctx, n.sid)
		init := renewModel{lastSeq: seq0, live: true, lease: lease0, deadline: row0.DeadlineAt, charged: 0, max: maxAttempts}
		order, ok := explain(init, [][]call[renewModel]{calls}, func(m renewModel) bool {
			return m.live == att.Live() && m.lease.Equal(att.LeaseExpiresAt) && m.charged == jr.Charged &&
				m.lastSeq == node.LastSeq && !(m.renewed && m.lost)
		})
		if !ok {
			rt.Fatalf("no order explains: heartbeats %+v, attempt %s lease %v (was %v), charged %d, last seq %d (I7)",
				obs, att.State, att.LeaseExpiresAt, lease0, jr.Charged, node.LastSeq)
		}
		rt.Logf("explained by %v", order)
	})
}

// ---- (2) final expiry against a late success ----

type expiryModel struct {
	decided string
	charged int
	phase   int // the reaper's steps after its outcome read: 0 → charge → 1 → decide → 2
	spent   bool
	settled bool // the attempt took part in a decision or was charged
}

// Pins: I4, I12, D11 (the first eligible success to reach Decide wins; else the failure).
func TestFinalExpiryVersusLateSuccessFamily(t *testing.T) {
	eachBackend(t, func(t *testing.T, pgURL string, b backend) {
		newCaseBudget(min(b.maxChecks, 30)).check(t, func(rt *rapid.T) {
			completeFirst := rapid.Bool().Draw(rt, "complete-before-release")
			gap := time.Duration(rapid.IntRange(0, 4).Draw(rt, "gap-ms")) * time.Millisecond / 2
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			e := newEnv(rt, pgURL, b)
			job, n, g := setupRunning(rt, ctx, e, 1)
			a := g.AttemptID
			e.clock.Advance(e.cfg.Limits.Lease)
			reaper := e.peer(rt, ctx, e.clock.Now())
			outKey := domain.OutcomeKey(job, a).String()
			bar := reaper.fault.Hold(objstore.OpGet, objstore.After, objstore.KeyIs(outKey))
			reapDone := make(chan error, 1)
			go func() { reapDone <- reaper.svc.ReaperTick(ctx) }()
			if err := bar.WaitArrived(ctx, 1); err != nil {
				rt.Fatalf("the reaper never read the outcome: %v", err)
			}
			// The reaper expired the attempt and found no outcome; now it lands.
			e.writeOutcome(rt, ctx, job, a, n, true)
			var ans control.CompleteAnswer
			var cerr error
			compDone := make(chan struct{})
			startComplete := func() {
				go func() {
					defer close(compDone)
					ans, cerr = e.svc.Complete(ctx, a)
				}()
			}
			if completeFirst {
				startComplete()
				time.Sleep(gap)
				bar.Release()
			} else {
				bar.Release()
				time.Sleep(gap)
				startComplete()
			}
			<-compDone
			if err := <-reapDone; err != nil {
				rt.Fatalf("ReaperTick: %v", err)
			}
			if cerr != nil {
				rt.Fatalf("Complete: %v", cerr)
			}
			if err := e.svc.ReaperTick(ctx); err != nil {
				rt.Fatalf("repair ReaperTick: %v", err)
			}
			published := readStable(rt, ctx, e.raw, domain.ResultKey(job).String(), 3)
			if published == nil {
				rt.Fatalf("no result.json after both proposals (I4)")
			}
			res, err := domain.DecodeResult(published)
			if err != nil {
				rt.Fatalf("result.json: %v", err)
			}
			row, _ := e.pg.GetJob(ctx, job)
			atts, _ := e.pg.JobAttempts(ctx, job)
			if res.State == domain.JobSucceeded {
				checkWinner(rt, ctx, e, job, res, atts)
			}
			if ans.Result == nil || resultKey(ans.Result) != resultKey(&res) || !ans.Recorded {
				rt.Fatalf("Complete answered recorded=%v %s; published %s (I12)", ans.Recorded, resultKey(ans.Result), resultKey(&res))
			}
			if uns, _ := e.pg.UnsettledLost(ctx, 10); len(uns) != 0 {
				rt.Fatalf("%d LOST attempts unsettled after repair", len(uns))
			}
			succ := "success:" + a.String()
			calls := []call[expiryModel]{
				{name: "complete", apply: func(m expiryModel) (expiryModel, bool) {
					if m.decided == "" {
						m.decided, m.settled = succ, true
					}
					return m, m.decided == resultKey(ans.Result)
				}},
				{name: "reaper-charge", apply: func(m expiryModel) (expiryModel, bool) {
					if m.phase != 0 {
						return m, false
					}
					m.phase = 1
					if !m.settled && m.decided == "" {
						m.charged++
						m.spent = m.charged >= 1
					}
					m.settled = true
					return m, true
				}},
				{name: "reaper-decide", apply: func(m expiryModel) (expiryModel, bool) {
					if m.phase != 1 {
						return m, false
					}
					m.phase = 2
					if m.spent && m.decided == "" {
						m.decided = string(domain.JobFailed) + ":" + domain.ReasonAttemptsExhausted
					}
					return m, true
				}},
			}
			order, ok := explain(expiryModel{}, [][]call[expiryModel]{calls}, func(m expiryModel) bool {
				return m.decided == resultKey(&res) && m.charged == row.Charged
			})
			if !ok {
				rt.Fatalf("no order explains: Complete %s, published %s, charged %d (I12)", resultKey(ans.Result), resultKey(&res), row.Charged)
			}
			rt.Logf("explained by %v", order)
		})
	})
}

// ---- (3) overlapping claims ----

type claimModel struct {
	pending []int        // job indexes still PENDING, in queue order
	resv    map[int]int  // node → vcpus reserved
	granted map[int]bool // job → granted
}

func (m claimModel) clone() claimModel {
	c := claimModel{pending: slices.Clone(m.pending), resv: map[int]int{}, granted: map[int]bool{}}
	for k, v := range m.resv {
		c.resv[k] = v
	}
	for k, v := range m.granted {
		c.granted[k] = v
	}
	return c
}

// Pins: I6 (reservations ≤ capacity at every commit), D23 (oldest first, head-of-line).
func TestOverlappingClaimsFamily(t *testing.T) {
	pgURL := pgstoretest.URL(t)
	newCaseBudget(30).check(t, func(rt *rapid.T) {
		nNodes := rapid.IntRange(1, 2).Draw(rt, "nodes")
		caps := make([]int, nNodes)
		for i := range caps {
			caps[i] = rapid.IntRange(1, 4).Draw(rt, fmt.Sprintf("node%d-vcpus", i))
		}
		nJobs := rapid.IntRange(2, 5).Draw(rt, "jobs")
		vcpus := make([]int, nJobs)
		for i := range vcpus {
			vcpus[i] = rapid.IntRange(1, 3).Draw(rt, fmt.Sprintf("job%d-vcpus", i))
		}
		nClaims := rapid.IntRange(2, 4).Draw(rt, "claims")
		claimNode := make([]int, nClaims)
		for i := range claimNode {
			claimNode[i] = rapid.IntRange(0, nNodes-1).Draw(rt, fmt.Sprintf("claim%d-node", i))
		}
		delays := drawDelays(rt, nClaims)
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		e := newEnv(rt, pgURL, memoryBackend)
		jobs := make([]domain.JobID, nJobs)
		for i := range jobs {
			jobs[i] = domain.NewJobID()
			req := request(i, 3)
			req.Resources.VCPUs = vcpus[i]
			if _, err := e.svc.Submit(ctx, jobs[i], req); err != nil {
				rt.Fatalf("Submit: %v", err)
			}
			e.clock.Advance(time.Millisecond) // accepted_at orders the queue
		}
		nodes := make([]node, nNodes)
		for i := range nodes {
			nodes[i] = node{id: domain.NewNodeID(), sid: domain.NewSessionID()}
			in := registerInput(nodes[i])
			in.Capacity.VCPUs = caps[i]
			if _, err := e.svc.Register(ctx, in); err != nil {
				rt.Fatalf("Register: %v", err)
			}
		}
		got := make([][]int, nClaims)
		errs := make([]error, nClaims)
		fns := make([]func(), nClaims)
		for i := range fns {
			fns[i] = func() {
				gs, err := e.svc.Claim(ctx, nodes[claimNode[i]].sid, domain.NewClaimID(), nodeFree)
				errs[i] = err
				for _, g := range gs {
					got[i] = append(got[i], slices.Index(jobs, g.Spec.JobID))
				}
			}
		}
		together(fns, delays)
		for i, err := range errs {
			if err != nil {
				rt.Fatalf("claim %d: %v", i, err)
			}
		}
		// I6 on the durable state.
		for i, n := range nodes {
			used := 0
			for _, j := range jobs {
				atts, _ := e.pg.JobAttempts(ctx, j)
				for _, a := range atts {
					if a.Live() && a.NodeID == n.id {
						used += a.VCPUs
					}
				}
			}
			if used > caps[i] {
				rt.Fatalf("node %d reserves %d of %d vcpus (I6)", i, used, caps[i])
			}
		}
		calls := make([]call[claimModel], nClaims)
		for i := range calls {
			calls[i] = call[claimModel]{name: fmt.Sprintf("claim%d(node %d → %v)", i, claimNode[i], got[i]),
				apply: func(m claimModel) (claimModel, bool) {
					m = m.clone()
					nd := claimNode[i]
					avail := caps[nd] - m.resv[nd]
					var want []int
					var rest []int
					stopped := false
					for _, j := range m.pending {
						if stopped || vcpus[j] > caps[nd] { // larger than the node: skipped
							rest = append(rest, j)
							continue
						}
						if vcpus[j] > avail {
							stopped = true // head of line
							rest = append(rest, j)
							continue
						}
						want = append(want, j)
						avail -= vcpus[j]
						m.resv[nd] += vcpus[j]
						m.granted[j] = true
					}
					m.pending = rest
					return m, slices.Equal(want, got[i])
				}}
		}
		init := claimModel{resv: map[int]int{}, granted: map[int]bool{}}
		for j := range jobs {
			init.pending = append(init.pending, j)
		}
		order, ok := explain(init, [][]call[claimModel]{calls}, func(claimModel) bool { return true })
		if !ok {
			rt.Fatalf("no sequential order of the claims explains the grants %v (nodes %v, jobs %v) (D23, I6)", got, caps, vcpus)
		}
		rt.Logf("explained by %v", order)
	})
}

// ---- (4) drain against claim ----

// Pins: I6 (a grant goes only to a node ACTIVE at grant time).
func TestDrainVersusClaimFamily(t *testing.T) {
	pgURL := pgstoretest.URL(t)
	newCaseBudget(30).check(t, func(rt *rapid.T) {
		nJobs := rapid.IntRange(1, 3).Draw(rt, "jobs")
		nClaims := rapid.IntRange(1, 2).Draw(rt, "claims")
		delays := drawDelays(rt, nClaims+1)
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		e := newEnv(rt, pgURL, memoryBackend)
		for i := range nJobs {
			if _, err := e.svc.Submit(ctx, domain.NewJobID(), request(i, 3)); err != nil {
				rt.Fatalf("Submit: %v", err)
			}
			e.clock.Advance(time.Millisecond)
		}
		n := e.register(rt, ctx)
		grants := make([]int, nClaims)
		errs := make([]error, nClaims+1)
		fns := []func(){func() { _, errs[nClaims] = e.svc.Drain(ctx, n.id) }}
		for i := range nClaims {
			fns = append(fns, func() {
				gs, err := e.svc.Claim(ctx, n.sid, domain.NewClaimID(), nodeFree)
				grants[i], errs[i] = len(gs), err
			})
		}
		together(fns, delays)
		for i, err := range errs {
			if err != nil {
				rt.Fatalf("call %d: %v", i, err)
			}
		}
		nodes, _ := e.pg.ListNodes(ctx)
		if len(nodes) != 1 || nodes[0].State != control.NodeDraining {
			rt.Fatalf("node after drain: %+v", nodes)
		}
		hb, err := e.svc.Heartbeat(ctx, control.HeartbeatReq{SessionID: n.sid, Seq: 1})
		if err != nil || !hb.Draining {
			rt.Fatalf("heartbeat after drain: %+v, %v; want Draining", hb, err)
		}
		type dm struct{ active, left int }
		calls := []call[dm]{{name: "drain", apply: func(m dm) (dm, bool) { m.active = 0; return m, true }}}
		for i := range nClaims {
			calls = append(calls, call[dm]{name: fmt.Sprintf("claim%d→%d", i, grants[i]), apply: func(m dm) (dm, bool) {
				want := 0
				if m.active == 1 {
					want = min(m.left, 4) // each default job takes 1 of the node's 4 vcpus
				}
				m.left -= want
				return m, want == grants[i]
			}})
		}
		if _, ok := explain(dm{active: 1, left: nJobs}, [][]call[dm]{calls}, func(dm) bool { return true }); !ok {
			rt.Fatalf("no order explains grants %v around the drain (I6)", grants)
		}
	})
}

// ---- (5) cancel against late success, final expiry and renewal ----

type cancelModel struct {
	decided string
	charged int
	bLive   bool
	bLease  time.Time
	bStop   bool
	rPhase  int // reaper steps: expire (0→1), charge (1→2), decide (2→3)
	rExp    bool
	rSpent  bool
}

// Pins: I4, I12, D19 (cancel is a terminal decision; whichever stores first wins).
func TestCancelVersusLateSuccessExpiryRenewalFamily(t *testing.T) {
	eachBackend(t, func(t *testing.T, pgURL string, b backend) {
		newCaseBudget(min(b.maxChecks, 30)).check(t, func(rt *rapid.T) {
			withSuccess := rapid.Bool().Draw(rt, "late-success")
			withRenew := rapid.Bool().Draw(rt, "renewal")
			withExpire := rapid.Bool().Draw(rt, "final-expiry")
			fault := rapid.SampledFrom([]rfault{fNone, fBefore, fLose}).Draw(rt, "cancel-result-fault")
			holdCancel := rapid.Bool().Draw(rt, "hold-cancel-result-write")
			expireOff := rapid.SampledFrom([]time.Duration{0, time.Millisecond}).Draw(rt, "expire-at")
			delays := drawDelays(rt, 4)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			e := newEnv(rt, pgURL, b)
			job, n, ga := setupRunning(rt, ctx, e, 2)
			a := ga.AttemptID
			e.clock.Advance(e.cfg.Limits.Lease)
			if err := e.svc.ReaperTick(ctx); err != nil { // A is LOST and charged
				rt.Fatalf("ReaperTick: %v", err)
			}
			gs, err := e.svc.Claim(ctx, n.sid, domain.NewClaimID(), nodeFree)
			if err != nil || len(gs) != 1 {
				rt.Fatalf("second claim: %d grants, %v", len(gs), err)
			}
			bID := gs[0].AttemptID
			b0, _ := e.pg.GetAttempt(ctx, bID)
			e.writeOutcome(rt, ctx, job, a, n, true) // A's late success
			canceller := e.peer(rt, ctx, e.clock.Now())
			renewer := e.peer(rt, ctx, b0.LeaseExpiresAt.Add(-time.Millisecond))
			reaper := e.peer(rt, ctx, b0.LeaseExpiresAt.Add(expireOff))
			resultKeyS := domain.ResultKey(job).String()
			canceller.installFault(resultKeyS, fault)
			var bar *objstore.Barrier
			if holdCancel {
				bar = canceller.fault.Hold(objstore.OpCreateIfAbsent, objstore.Before, objstore.KeyIs(resultKeyS))
			}

			var cres domain.Result
			var cerr, serr, herr, rerr error
			var sans control.CompleteAnswer
			var hans control.HeartbeatAnswer
			fns := []func(){func() { cres, cerr = canceller.svc.Cancel(ctx, job) }}
			if withSuccess {
				fns = append(fns, func() { sans, serr = e.svc.Complete(ctx, a) })
			}
			if withRenew {
				fns = append(fns, func() { hans, herr = renewer.svc.Heartbeat(ctx, hbReq(n, 1, bID, false)) })
			}
			if withExpire {
				fns = append(fns, func() { rerr = reaper.svc.ReaperTick(ctx) })
			}
			if bar != nil {
				go func() {
					wctx, wcancel := context.WithTimeout(ctx, 200*time.Millisecond)
					defer wcancel()
					_ = bar.WaitArrived(wctx, 1)
					time.Sleep(delays[3])
					bar.Release()
				}()
			}
			together(fns, delays)
			if bar != nil {
				bar.Release()
			}
			cInfra := cerr != nil && errors.Is(cerr, domain.ErrInfrastructure)
			for what, err := range map[string]error{"cancel": cerr, "complete": serr, "heartbeat": herr, "reaper": rerr} {
				if err != nil && !(what == "cancel" && cInfra) {
					rt.Fatalf("%s: %v", what, err)
				}
			}
			if fault == fNone && cInfra {
				rt.Fatalf("cancel failed with no fault: %v", cerr)
			}
			// flamed "dies" around the cancel's result write and comes back: the restart
			// publishes the stored decision; the resent cancel answers it.
			canceller.fault.Reset()
			e.restart(rt, ctx)
			if cInfra {
				if cres, cerr = e.svc.Cancel(ctx, job); cerr != nil {
					rt.Fatalf("resent cancel: %v", cerr)
				}
			}
			published := readStable(rt, ctx, e.raw, resultKeyS, 3)
			if published == nil {
				rt.Fatalf("no result.json after a cancel (I12)")
			}
			res, _ := domain.DecodeResult(published)
			if resultKey(&cres) != resultKey(&res) {
				rt.Fatalf("cancel answered %s; published %s (I12)", resultKey(&cres), resultKey(&res))
			}
			if withSuccess && (sans.Result == nil || resultKey(sans.Result) != resultKey(&res)) {
				rt.Fatalf("Complete(A) answered %s; published %s (I12)", resultKey(sans.Result), resultKey(&res))
			}
			row, _ := e.pg.GetJob(ctx, job)
			if !row.State.Terminal() || string(row.Decision) != string(published) {
				rt.Fatalf("row %s; result.json %q (I4)", row.State, published)
			}
			atts, _ := e.pg.JobAttempts(ctx, job)
			if res.State == domain.JobSucceeded {
				checkWinner(rt, ctx, e, job, res, atts)
			}
			bRow, _ := e.pg.GetAttempt(ctx, bID)

			succ := "success:" + a.String()
			cancelled := string(domain.JobCancelled) + ":" + domain.ReasonCancelled
			failed := string(domain.JobFailed) + ":" + domain.ReasonAttemptsExhausted
			calls := []call[cancelModel]{{name: "cancel", failed: cInfra, apply: func(m cancelModel) (cancelModel, bool) {
				if m.decided == "" {
					m.decided = cancelled
					m.bStop = m.bStop || m.bLive
				}
				return m, cInfra || m.decided == resultKey(&cres)
			}}}
			if withSuccess {
				calls = append(calls, call[cancelModel]{name: "complete(A)", apply: func(m cancelModel) (cancelModel, bool) {
					if m.decided == "" {
						m.decided = succ
						m.bStop = m.bStop || m.bLive
					}
					return m, sans.Recorded && m.decided == resultKey(sans.Result)
				}})
			}
			if withRenew {
				now := renewer.clock.Now()
				calls = append(calls, call[cancelModel]{name: "renew(B)", apply: func(m cancelModel) (cancelModel, bool) {
					if m.bLive && m.bLease.After(now) {
						m.bLease = now.Add(e.cfg.Limits.Lease)
					}
					stop := !(m.bLive && m.bLease.After(now)) || m.bStop
					return m, hans.Accepted && stop == slices.Contains(hans.Stop, bID)
				}})
			}
			if withExpire {
				now := reaper.clock.Now()
				calls = append(calls,
					call[cancelModel]{name: "reaper-expire", apply: func(m cancelModel) (cancelModel, bool) {
						if m.rPhase != 0 {
							return m, false
						}
						m.rPhase = 1
						if m.bLive && !m.bLease.After(now) {
							m.bLive, m.rExp = false, true
						}
						return m, true
					}, alt: func(m cancelModel) (cancelModel, bool) {
						// ExpireLeases skips a row another transaction holds (FOR UPDATE
						// SKIP LOCKED): Complete's or cancel's Decide locks B to request
						// its stop. The sweep then leaves B for its next tick (checked
						// below); it never renews it.
						if m.rPhase != 0 {
							return m, false
						}
						m.rPhase = 1
						return m, true
					}},
					call[cancelModel]{name: "reaper-charge", apply: func(m cancelModel) (cancelModel, bool) {
						if m.rPhase != 1 {
							return m, false
						}
						m.rPhase = 2
						if m.rExp && m.decided == "" {
							m.charged++
							m.rSpent = m.charged >= 2
						}
						return m, true
					}},
					call[cancelModel]{name: "reaper-decide", apply: func(m cancelModel) (cancelModel, bool) {
						if m.rPhase != 2 {
							return m, false
						}
						m.rPhase = 3
						if m.rSpent && m.decided == "" {
							m.decided = failed
						}
						return m, true
					}})
			}
			init := cancelModel{charged: 1, bLive: true, bLease: b0.LeaseExpiresAt}
			order, ok := explain(init, [][]call[cancelModel]{calls}, func(m cancelModel) bool {
				return m.decided == resultKey(&res) && m.charged == row.Charged && m.bLive == bRow.Live() &&
					m.bStop == bRow.StopRequested && (!m.bLive || m.bLease.Equal(bRow.LeaseExpiresAt))
			})
			if !ok {
				rt.Fatalf("no order explains: cancel %s (infra %v), complete %s, heartbeat %+v, published %s, charged %d, B %s stop %v lease %v (was %v)",
					resultKey(&cres), cInfra, resultKey(sans.Result), hans, resultKey(&res), row.Charged, bRow.State,
					bRow.StopRequested, bRow.LeaseExpiresAt, b0.LeaseExpiresAt)
			}
			rt.Logf("explained by %v", order)
			if withExpire && bRow.Live() && !bRow.LeaseExpiresAt.After(reaper.clock.Now()) {
				// The sweep skipped B: the next tick must expire it.
				if err := reaper.svc.ReaperTick(ctx); err != nil {
					rt.Fatalf("ReaperTick: %v", err)
				}
				if again, _ := e.pg.GetAttempt(ctx, bID); again.Live() {
					rt.Fatalf("B is %s with lease %v at %v after a second tick (I7)", again.State, again.LeaseExpiresAt, reaper.clock.Now())
				}
			}
		})
	})
}

func (p *peer) installFault(key string, f rfault) {
	switch f {
	case fBefore:
		p.fault.FailNext(objstore.OpCreateIfAbsent, objstore.KeyIs(key), 1)
	case fLose:
		p.fault.LoseResponses(objstore.OpCreateIfAbsent, objstore.KeyIs(key), 1)
	}
}

// ---- (6) duplicate and reordered Register ----

type regModel struct {
	session string            // the node's current session ("" none)
	ended   map[string]string // session → end reason
	known   map[string]bool
	lostA   bool // the first session's attempt went through the loss path
}

func (m regModel) clone() regModel {
	c := m
	c.ended, c.known = map[string]string{}, map[string]bool{}
	for k, v := range m.ended {
		c.ended[k] = v
	}
	for k, v := range m.known {
		c.known[k] = v
	}
	return c
}

type regCall struct {
	sid domain.SessionID
	sup *domain.SessionID
}

// Pins: I8 (Register is idempotent by session), B4 (one takeover per predecessor).
func TestRegisterDuplicateReorderFamily(t *testing.T) {
	pgURL := pgstoretest.URL(t)
	newCaseBudget(30).check(t, func(rt *rapid.T) {
		existing := rapid.Bool().Draw(rt, "node-registered-before")
		s1, s2, s3 := domain.NewSessionID(), domain.NewSessionID(), domain.NewSessionID()
		var menu []regCall
		if existing {
			menu = []regCall{{s1, nil}, {s2, &s1}, {s2, &s1}, {s3, &s2}, {s3, &s1}, {s2, nil}}
		} else {
			menu = []regCall{{s1, nil}, {s1, nil}, {s2, nil}, {s2, &s1}, {s3, &s2}}
		}
		k := rapid.IntRange(2, 4).Draw(rt, "calls")
		picks := make([]regCall, k)
		for i := range picks {
			picks[i] = rapid.SampledFrom(menu).Draw(rt, fmt.Sprintf("call%d", i))
		}
		delays := drawDelays(rt, k)
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		e := newEnv(rt, pgURL, memoryBackend)
		nid := domain.NewNodeID()
		var aID domain.AttemptID
		var job domain.JobID
		init := regModel{ended: map[string]string{}, known: map[string]bool{}}
		if existing {
			job = domain.NewJobID()
			if _, err := e.svc.Submit(ctx, job, request(0, 3)); err != nil {
				rt.Fatalf("Submit: %v", err)
			}
			if _, err := e.svc.Register(ctx, registerInput(node{id: nid, sid: s1})); err != nil {
				rt.Fatalf("Register: %v", err)
			}
			gs, err := e.svc.Claim(ctx, s1, domain.NewClaimID(), nodeFree)
			if err != nil || len(gs) != 1 {
				rt.Fatalf("Claim: %v", err)
			}
			aID = gs[0].AttemptID
			init.session, init.known[s1.String()] = s1.String(), true
		}
		type reply struct {
			kind    string // ok, fenced:<reason>
			session string
		}
		replies := make([]reply, k)
		fns := make([]func(), k)
		for i, p := range picks {
			fns[i] = func() {
				in := registerInput(node{id: nid, sid: p.sid})
				in.Supersedes = p.sup
				ans, err := e.svc.Register(ctx, in)
				var fe *control.FencedError
				switch {
				case err == nil && ans.Node.SessionID != nil:
					replies[i] = reply{kind: "ok", session: ans.Node.SessionID.String()}
				case errors.As(err, &fe):
					replies[i] = reply{kind: "fenced:" + fe.Reason}
				default:
					replies[i] = reply{kind: "error: " + fmt.Sprint(err)}
				}
			}
		}
		together(fns, delays)
		for i, r := range replies {
			if r.kind != "ok" && r.kind[:7] != "fenced:" {
				rt.Fatalf("Register %d (session %s supersedes %v) answered %s; a duplicate must get the same answer (I8)",
					i, picks[i].sid, picks[i].sup, r.kind)
			}
		}
		nodes, _ := e.pg.ListNodes(ctx)
		cur := ""
		if len(nodes) == 1 && nodes[0].SessionID != nil {
			cur = nodes[0].SessionID.String()
		}
		calls := make([]call[regModel], k)
		for i, p := range picks {
			sup := ""
			if p.sup != nil {
				sup = p.sup.String()
			}
			calls[i] = call[regModel]{name: fmt.Sprintf("reg(%s sup %s)→%s", p.sid.String()[:6], sup, replies[i].kind),
				apply: func(m regModel) (regModel, bool) {
					m = m.clone()
					sid := p.sid.String()
					want := "ok"
					switch {
					case m.known[sid]:
						if r, ended := m.ended[sid]; ended {
							want = "fenced:" + control.FenceExpired
							if r == "superseded" {
								want = "fenced:" + control.FenceSuperseded
							}
						}
					case m.session != "" && sup != m.session:
						want = "fenced:" + control.FenceNodeBusy
					default:
						if m.session != "" {
							m.ended[m.session] = "superseded"
							if m.session == s1.String() && existing {
								m.lostA = true
							}
						}
						m.known[sid], m.session = true, sid
					}
					ok := replies[i].kind == want && (want != "ok" || replies[i].session == sid)
					return m, ok
				}}
		}
		order, ok := explain(init, [][]call[regModel]{calls}, func(m regModel) bool {
			if m.session != cur {
				return false
			}
			for sid := range m.known {
				s, _ := domain.ParseSessionID(sid)
				_, err := e.pg.CheckSession(ctx, s)
				if _, ended := m.ended[sid]; ended != (err != nil) {
					return false
				}
			}
			if existing {
				a, _ := e.pg.GetAttempt(ctx, aID)
				if m.lostA != (a.State == domain.AttemptLost) {
					return false
				}
			}
			return true
		})
		if !ok {
			kinds := make([]string, k)
			for i, r := range replies {
				kinds[i] = r.kind
			}
			rt.Fatalf("no order explains Register replies %v, node session %s (I8)", kinds, cur)
		}
		if existing {
			row, _ := e.pg.GetJob(ctx, job)
			a, _ := e.pg.GetAttempt(ctx, aID)
			if a.State == domain.AttemptLost && (row.Charged != 1 || row.State != domain.JobPending) {
				rt.Fatalf("superseded attempt LOST but job %s charged %d; the loss path must charge it", row.State, row.Charged)
			}
		}
		rt.Logf("explained by %v", order)
	})
}
