// Story: a backlog meets a run of faults, the faults stop, and everything that can run
// finishes in bounded time while what cannot run says why.
//
// What these tests prove (I5, with I3 and I4 on the way): take a finite backlog of
// three to six jobs (image amd64-only, multi-arch or arm64-only; arch any, amd64 or
// arm64; one or two vcpus; one to three attempts; 1 s or 5 s timeouts) and one amd64 node
// whose fake agent heartbeats, claims and completes every second of injected time, plus
// an arm64 node that joins late or never. The first F grants (F = 0..6) meet generated
// faults: a failure or timeout outcome, an attempt the agent stops naming (its lease
// runs out), one the agent reports stopped, one released (drain), the agent restarting
// and taking its node over, or the agent freezing past the session TTL and rejoining.
// Once faults stop: every job with an eligible node becomes terminal within
// B = session TTL + lease + 3 s × backlog + 4 s of the later of the last fault and the
// eligible node joining, the bound for one attempt at a time; with exactly one
// result.json each, charged ≤ max_attempts and dispatched ≤ max_dispatches. A job whose
// only eligible node never joins stays PENDING and GetJob reports no_eligible_node (also
// while the arm64 node has not joined yet, for one that later runs: it waits, then runs);
// a job pinned to an architecture its image lacks is refused at submit and written
// nowhere.
// How they probe: the real Service on real Postgres and the in-memory store with the
// model property's timing (10 s lease, 15 s session TTL, 3 s stage and collect budgets);
// the test is the agent, the clock moves one second per step and the reaper ticks each
// step. 20 cases by default; -rapid.checks=N runs N.
// What they do not prove: the bound under concurrent faults (the families), with a real
// agent's timers or VMs, or for a backlog larger than six.
// Skips unless FLAME_TEST_PG_URL is set.
package control_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"pgregory.net/rapid"

	"github.com/nickstrad/flamethrower/internal/control"
	"github.com/nickstrad/flamethrower/internal/domain"
	"github.com/nickstrad/flamethrower/internal/pgstore/pgstoretest"
)

// lAtt is an attempt as the fake agent holds it.
type lAtt struct {
	id       domain.AttemptID
	job      domain.JobID
	kind     string // success, failure, timeout, vanish, stopped, release
	started  bool
	finishAt time.Time
}

type lAgent struct {
	spec      nodeSpec
	sid       domain.SessionID
	seq       int64
	held      []*lAtt
	frozenTil time.Time
	joined    bool
}

// Pins: I5 (and I3, I4 at the end).
func TestLivenessAfterFaults(t *testing.T) {
	pgURL := pgstoretest.URL(t)
	stats := modelStats{}
	defer func() { t.Logf("what the cases reached:\n%s", stats) }()
	newCaseBudget(20).check(t, func(rt *rapid.T) {
		nJobs := rapid.IntRange(3, 6).Draw(rt, "backlog")
		reqs := make([]jobReq, nJobs)
		for i := range reqs {
			reqs[i] = jobReq{variant: i,
				tag:         rapid.SampledFrom([]string{imageTag, "multi", "multi", "arm"}).Draw(rt, fmt.Sprintf("job%d-tag", i)),
				arch:        rapid.SampledFrom([]string{domain.ArchAny, domain.ArchAny, domain.ArchAMD64, domain.ArchARM64}).Draw(rt, fmt.Sprintf("job%d-arch", i)),
				vcpus:       rapid.IntRange(1, 2).Draw(rt, fmt.Sprintf("job%d-vcpus", i)),
				maxAttempts: rapid.IntRange(1, 3).Draw(rt, fmt.Sprintf("job%d-attempts", i)),
				timeoutS:    rapid.SampledFrom([]int{1, 5}).Draw(rt, fmt.Sprintf("job%d-timeout", i))}
		}
		faults := rapid.SliceOfN(rapid.SampledFrom([]string{"failure", "timeout", "vanish", "stopped", "release", "restart", "freeze"}), 0, 6).Draw(rt, "faults")
		armJoins := rapid.IntRange(-1, 12).Draw(rt, "arm-node-joins-at-step") // -1: never
		amdCap := rapid.IntRange(2, 4).Draw(rt, "amd-vcpus")

		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		e := newEnvWith(rt, pgURL, memoryBackend, modelConfig)
		e.publishImage(rt, ctx, "multi", domain.ArchAMD64, domain.ArchARM64)
		e.publishImage(rt, ctx, "arm", domain.ArchARM64)
		lim := e.cfg.Limits

		// The backlog: refused pins are written nowhere (slice 5).
		var jobs []domain.JobID
		armOnly := map[domain.JobID]bool{}
		for i, r := range reqs {
			id := domain.NewJobID()
			_, err := e.svc.Submit(ctx, id, r.request())
			if len(r.archs()) == 0 {
				if !errors.Is(err, domain.ErrValidation) {
					rt.Fatalf("job %d pinned to %s on image %s: %v; want refused at submit", i, r.arch, r.tag, err)
				}
				if _, gerr := e.pg.GetJob(ctx, id); !errors.Is(gerr, domain.ErrNotFound) {
					rt.Fatalf("refused job %d has a row (%v)", i, gerr)
				}
				if keys := listKeys(rt, ctx, e.raw, domain.JobPrefix(id)); len(keys) != 0 {
					rt.Fatalf("refused job %d wrote %v", i, keys)
				}
				continue
			}
			if err != nil {
				rt.Fatalf("Submit %d: %v", i, err)
			}
			jobs = append(jobs, id)
			armOnly[id] = !slices.Contains(r.archs(), domain.ArchAMD64)
		}

		agents := []*lAgent{{spec: nodeSpec{id: domain.NewNodeID(), arch: domain.ArchAMD64, caps: []string{domain.CapFirecracker},
			capy: control.Capacity{VCPUs: amdCap, MemMiB: 4096, DiskMiB: 8192}}}}
		if armJoins >= 0 {
			agents = append(agents, &lAgent{spec: nodeSpec{id: domain.NewNodeID(), arch: domain.ArchARM64,
				caps: []string{domain.CapFirecracker}, capy: control.Capacity{VCPUs: 2, MemMiB: 4096, DiskMiB: 8192}}})
		}
		join := func(a *lAgent, takeover bool) {
			old := a.sid
			a.sid, a.seq, a.held = domain.NewSessionID(), 0, nil
			in := control.RegisterInput{NodeID: a.spec.id, SessionID: a.sid, Name: "node-" + a.spec.arch, Arch: a.spec.arch,
				Capabilities: a.spec.caps, FCVersion: "v1.19.0", Capacity: a.spec.capy}
			if takeover {
				in.Supersedes = &old
			}
			if _, err := e.svc.Register(ctx, in); err != nil {
				rt.Fatalf("Register %s: %v", a.spec.arch, err)
			}
			a.joined = true
		}
		join(agents[0], false)

		waitReason := func(id domain.JobID) string {
			v, err := e.svc.GetJob(ctx, id)
			if err != nil {
				rt.Fatalf("GetJob: %v", err)
			}
			return v.WaitReason
		}
		// Before the arm64 node joins, an arm-only job waits with a reason.
		for _, id := range jobs {
			if armOnly[id] {
				if w := waitReason(id); w != domain.ReasonNoEligibleNode {
					rt.Fatalf("arm-only job waits %q with no arm64 node; want %s (I5)", w, domain.ReasonNoEligibleNode)
				}
			}
		}

		eligible := func(id domain.JobID) bool { return !armOnly[id] || armJoins >= 0 }
		lastFault, joinedAt := 0, 0
		bound := int((lim.SessionTTL+lim.Lease)/time.Second) + 3*len(jobs) + 4
		finishedAt := -1
		for step := 0; step < 400; step++ {
			now := e.clock.Now()
			if step == armJoins {
				join(agents[1], false)
				joinedAt = step
			}
			for _, a := range agents {
				if !a.joined || now.Before(a.frozenTil) {
					continue
				}
				// Heartbeat: every attempt held but the vanished ones; leased ones started;
				// stopped ones reported once.
				a.seq++
				req := control.HeartbeatReq{SessionID: a.sid, Seq: a.seq}
				var keep []*lAtt
				for _, h := range a.held {
					switch {
					case h.kind == "vanish":
						keep = append(keep, h)
						continue
					case h.kind == "stopped":
						req.Stopped = append(req.Stopped, control.StoppedAttempt{AttemptID: h.id, Reason: domain.ReasonRunnerFailed})
						continue
					}
					req.Holding = append(req.Holding, h.id)
					if !h.started {
						req.Started, h.started = append(req.Started, h.id), true
					}
					keep = append(keep, h)
				}
				a.held = keep
				ans, err := e.svc.Heartbeat(ctx, req)
				var fe *control.FencedError
				if errors.As(err, &fe) {
					join(a, false) // expired: kill everything, register a new session
					continue
				} else if err != nil {
					rt.Fatalf("Heartbeat: %v", err)
				}
				a.held = slices.DeleteFunc(a.held, func(h *lAtt) bool { return slices.Contains(ans.Stop, h.id) && h.kind != "vanish" })
				// Finish what is due.
				var still []*lAtt
				for _, h := range a.held {
					if h.kind == "vanish" || now.Before(h.finishAt) {
						still = append(still, h)
						continue
					}
					if h.kind == "release" {
						if err := e.svc.Release(ctx, a.sid, h.id); err != nil {
							rt.Fatalf("Release: %v", err)
						}
						continue
					}
					n := node{id: a.spec.id, sid: a.sid}
					o := outcomeFor(h.job, h.id, n, h.kind == "success")
					if h.kind == "timeout" {
						o.State, o.Reason, o.ExitCode = domain.AttemptTimedOut, domain.ReasonRunTimeout, nil
					}
					if h.kind == "success" {
						if err := e.raw.CreateIfAbsent(ctx, domain.OutputKey(h.job, h.id).String(), outputFor(h.id)); err != nil {
							rt.Fatalf("write output: %v", err)
						}
					}
					if err := e.raw.CreateIfAbsent(ctx, domain.OutcomeKey(h.job, h.id).String(), domain.Encode(o)); err != nil {
						rt.Fatalf("write outcome: %v", err)
					}
					if _, err := e.svc.Complete(ctx, h.id); err != nil {
						rt.Fatalf("Complete: %v", err)
					}
				}
				a.held = still
				// Claim.
				gs, err := e.svc.Claim(ctx, a.sid, domain.NewClaimID(), a.spec.capy)
				if errors.As(err, &fe) {
					join(a, false)
					continue
				} else if err != nil {
					rt.Fatalf("Claim: %v", err)
				}
				for _, g := range gs {
					kind := "success"
					if len(faults) > 0 {
						kind, faults = faults[0], faults[1:]
						lastFault = step
						stats["fault "+kind]++
					}
					h := &lAtt{id: g.AttemptID, job: g.Spec.JobID, kind: kind, finishAt: now.Add(time.Second)}
					switch kind {
					case "restart": // the agent restarts and takes its node over; the attempt is lost
						join(a, true)
					case "freeze": // stops heartbeating past the TTL, then rejoins
						a.frozenTil = now.Add(lim.SessionTTL + time.Second)
						a.held = append(a.held, h)
					default:
						a.held = append(a.held, h)
					}
					if kind == "restart" || kind == "freeze" {
						break
					}
				}
			}
			e.clock.Advance(time.Second)
			if err := e.svc.ReaperTick(ctx); err != nil {
				rt.Fatalf("ReaperTick: %v", err)
			}
			done := true
			for _, id := range jobs {
				row, err := e.pg.GetJob(ctx, id)
				if err != nil {
					rt.Fatalf("GetJob: %v", err)
				}
				if eligible(id) && !row.State.Terminal() {
					done = false
				}
			}
			if done {
				finishedAt = step
				break
			}
		}
		start := max(lastFault, joinedAt)
		if finishedAt < 0 || finishedAt > start+bound {
			var states []string
			for _, id := range jobs {
				row, _ := e.pg.GetJob(ctx, id)
				states = append(states, fmt.Sprintf("%s(charged %d/%d, dispatched %d/%d)", row.State, row.Charged, row.MaxAttempts,
					row.Dispatched, row.MaxDispatches))
			}
			rt.Fatalf("eligible jobs not all terminal by step %d (faults stopped at %d, arm node at %d, bound %d): %v (I5)",
				finishedAt, lastFault, joinedAt, bound, states)
		}
		for _, id := range jobs {
			row, _ := e.pg.GetJob(ctx, id)
			if row.Charged > row.MaxAttempts || row.Dispatched > row.MaxDispatches {
				rt.Fatalf("job %s charged %d/%d dispatched %d/%d (I3)", id, row.Charged, row.MaxAttempts, row.Dispatched, row.MaxDispatches)
			}
			res := readStable(rt, ctx, e.raw, domain.ResultKey(id).String(), 2)
			if !eligible(id) {
				if row.State != domain.JobPending || res != nil {
					rt.Fatalf("job with no eligible node is %s (result %q); want PENDING (I5)", row.State, res)
				}
				if w := waitReason(id); w != domain.ReasonNoEligibleNode {
					rt.Fatalf("job with no eligible node waits %q; want %s (I5)", w, domain.ReasonNoEligibleNode)
				}
				continue
			}
			if res == nil || string(res) != string(row.Decision) {
				rt.Fatalf("terminal job %s: result.json %q, decision %q (I4)", row.State, res, row.Decision)
			}
		}
		rt.Logf("finished at step %d (faults stopped at %d, arm node at %d, bound %d)", finishedAt, lastFault, joinedAt, bound)
		stats[fmt.Sprintf("finished within %2d%% of the bound", 10*((10*(finishedAt-start))/bound))]++
		if !slices.ContainsFunc(jobs, eligible) || len(jobs) < len(reqs) {
			stats["backlog had refused or never-eligible jobs"]++
		}
	})
}
