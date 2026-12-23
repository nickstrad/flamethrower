# Strengthening step 3: injected agent clock and the agent property — Opus 5.5 — 2026-12-23

Branch / commits: worktree `agent-a16c497b1bf969e19` off `opus/strengthen` (= main 2b8d091);
uncommitted, integrated by the coordinator.

## What was done

- `internal/agent/clock.go`: a `Clock` interface (Now, NewTimer, NewTicker; standard-library
  types only) and `RealClock`. `Config.Clock`, `BlobCache.UseClock` and `AttemptPlan.Clock`
  inject it; nil means the wall clock, so existing callers are unchanged. Every direct time
  call in agent product code now goes through it 1:1 (register's lastAccepted, sleepCtx,
  drain deadline, selfFenceWatch ticker and since, beat's sent and since, runGrant stamps,
  the Complete retry's sleep, the log-flush ticker, the cache's lastUsed and space poll).
  Call deadlines stay `context.WithTimeout` on the wall clock. `internal/vmm/firecracker`,
  `cgroup` and `slots` keep the wall clock: they time a real VMM process and real files,
  which a manual clock cannot make pass.
- `agent_work/scripts/check-imports.sh` fails on a direct `time.Now/Since/Until/Sleep/After/
  AfterFunc/Tick/NewTimer/NewTicker` call in `internal/agent/*.go` outside `clock.go`
  (planted `time.Now()` in cache.go: exit 1, line named).
- `internal/agent/agenttest`: the manual clock (Advance fires due timers in order; `Scope`
  whose `Kill` runs a dead instance's time out), with unit tests.
- `internal/vmm/vmmtest.Runner`: optional `Clock` and `Waiting` hook.
- New crash points `agent.after_register` and `agent.after_session_file` in `register`
  (documented in `docs/knowledge/operating-flamethrower.md`; PLAN.md lists no crash point
  names, so no plan change). `Run` sends the heartbeat loop's result from a deferred call so
  an in-process crash (Goexit) in that goroutine does not hang Run; no production change.
- `internal/agentprop` (doc.go + `agent_int_test.go`): `TestAgentAgainstControlPlane`, the
  stateful property (see its story header and `agent_work/kb/agent-property.md`).
- Verified: gofmt, `go vet ./...`, `go test ./internal/agent/... ./internal/vmm/...`,
  `go test -race` on agent, agenttest, vmmtest, runnertest and agentprop (4 cases, PG);
  the property with the Makefile INT_ENV: default (6 cases) 3 runs ~30 s each, 40 cases
  twice (2 m 54 s and 4 m 45 s), PASS. Mutations, each restored (`git diff` clean of them):
  (a) finding 3 reverted (Run ignores `drainReq`): seed 1335043009941014745, `drain (finding
  3): Run had not returned 16s of clock time after Service.Drain (bound 15.9s)`, reproduced
  2 of 2, passes restored; (b) a2 reverted (selfFenceWatch never kills): seed
  3794402890476853612, `self-fence (PLAN.md 2.4, review a2): VM … still running 8.75s after
  the last accepted heartbeat (SelfFence 8s)`, reproduced 2 of 2 seeded runs (rapid called
  the shrink "flaky"), passes restored; (c) planted `time.Now()`: check-imports exit 1.

## Pain points

`agent_work/pain-points/2026-12-23-rapid-shrink-flaky-on-real-goroutines.md` (new): rapid
reports a real failure as "flaky" when shrinking a property with real goroutines; rerun the
seed.

## Scripts

`agent_work/scripts/check-imports.sh` changed (clock rule) and its index line in
`agent_work/scripts/README.md` updated with the last run and the planted-call result. No new
script: the property is a Go test run with the Makefile env.

## Knowledge

`agent_work/kb/agent-property.md` (new, indexed in `agent_work/kb/README.md`): how the
property is built, settling, in-process crashes and the state-directory flock, seeds,
bounds. `docs/knowledge/operating-flamethrower.md`: the two new crash points.

## Questions

`agent_work/questions/2026-12-23-drain-of-lost-node.md` (new, planner): a drain of a node
that is not ACTIVE answers success and is forgotten when the agent re-registers. Progress
note appended to `agent_work/questions/2026-12-23-deferred-review-minors.md` (items 2, 8,
13).
