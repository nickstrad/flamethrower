# Follow-up batch (Nick's rulings of 2026-12-23): SOL-1 cleanup, slice 4 cancel leg, GC lock re-check, Sol promotions, rebuild ruling — Opus 5.5 — 2026-12-23

Branch / commits: `opus/followups` from `main` b6cda99 (`git log b6cda99..opus/followups`).
Report: `/root/runs/flamethrower-2026-12-22/followups-report.md`. Items B (cancel leg and
the CLI replay race, `internal/clustertest`) and D (the in-process promotions and
`make probe-s8`) were built by two Opus helpers in their own worktrees and integrated here;
A, C, E and the left-down gate case by the main session.

## What was done

- A (SOL-1): each attempt has a guard process (`internal/vmm/cgroup/guard_linux.go`, wired
  through `agent.Config.Guard` in `cmd/flame-agent`) that removes the attempt directory and
  cgroup if its agent dies; PLAN.md 2.4 describes it. Sol's `s4-left-down` fixture (run from
  a scratch copy on this repo's compose) failed at b6cda99, passed with the fix, and failed
  again with only the wiring removed. `demo-s4` checks a1 while it is still down: `PASS`.
  Gate case: `TestLeftDownNodeKeepsNoAttemptState` (real agent, stand-in VMM), 5/5, and
  fails with the wiring removed; unit tests in `internal/vmm/cgroup`, which fail with the
  guard's EOF branch neutered.
- B: `TestCancelCrashAtResultWrite` (real `flamed` killed at `decide.after_intent` and
  `decide.after_result`, compared to an uncrashed baseline) and
  `TestCancelCLIReplayAgainstLateSuccess`, 5/5; six product mutations caught; no defect.
- C: `control.RunGC` checks the maintenance lock before the first delete and every 16;
  `TestGCStopsWhenItsLockIsLostMidRun_I14` 5/5; the old single check deleted every key.
- D: paired keys and drive boundaries (fast gate), delayed-claim handoff and the
  LOST/ABANDONED cancel orders (integration gate, both stores), `make probe-s8`; the
  raw-console tee and `TestSolClassify` left unpromoted with reasons (report).
- E: the rebuild best-effort ruling (L237-1) is recorded in
  `docs/knowledge/operating-flamethrower.md` and on `Service.Rebuild`; no behavior change.

## Pain points

Added `2026-12-23-cli-process-never-races-an-inprocess-call.md`,
`2026-12-23-wire-result-is-not-result-json-bytes.md`,
`2026-12-23-shared-seaweedfs-recreated-mid-test.md` (root cause added by the main session:
`docker compose up` from a worktree recreates the shared container) and
`2026-12-23-zsh-env-string-fakes-a-caught-mutation.md`; updated
`2026-12-23-edited-running-demo-script.md`. Resolved
`resolved/2026-12-23-empty-agent-cgroups-accumulate.md` (`demo_cleanup` removes the run's
empty agent cgroups).

## Scripts

Changed `agent_work/scripts/model-mutations.sh` (six mutations for the promoted cases) and
its index line. Product-side: `scripts/probe-s8.sh` (`make probe-s8`) and the
`demo_cleanup` change in `scripts/lib-demo.sh`. Sol's `cluster.py` was run from a scratch
copy, not kept: the left-down case is now a Go test in the gate.

## Knowledge

Added `agent_work/kb/clustertest.md` (indexed); appended to
`agent_work/kb/harness-gotchas.md`. Updated `docs/knowledge/operating-flamethrower.md`
(guard processes, gc's lock re-check, rebuild's best-effort ruling) and
`docs/knowledge/demo-oracles.md` (slice 4's left-down and cancel-leg rows now hold).

## Questions

Answered and moved `agent_work/questions/answered/2026-12-23-slice4-left-down-cleanup.md`.
Struck items A1 and A3 in `agent_work/questions/2026-12-23-deferred-review-minors.md`.
Filed `agent_work/questions/2026-12-23-followups-open-points.md` (the helpers' open
points: Complete's `Recorded` flag for an ABANDONED attempt, `flame job cancel` not
resending, the Redpanda reference in the rebuild ruling).
