# Follow-up batch repair round, F1 (cgroup left behind) — Opus 5.5 — 2026-12-23

Branch / commits: `opus/followups`; ffbc097 (fix + unit tests), dbfe019 (gate case), and
the docs/agent_work commit after them.

## What was done

- Guard script (`internal/vmm/cgroup/guard_linux.go`): after EOF it retries `rmdir` of the
  attempt cgroup, re-arming `cgroup.kill`, backoff 10–200 ms, bounded by `RemoveWait`
  (30 s, passed as `$2`); failure is written to the agent's stderr and the guard exits 1.
  It no longer concludes anything from `cgroup.procs`.
- Go side (`cgroup_linux.go`): `WaitEmpty` waits for `populated 0` in `cgroup.events`;
  `Group.Remove` and `Root.Sweep` retry `EBUSY` with backoff (bounded) and return a real
  error; `Sweep` bounds each leftover with `RemoveWait`.
- New unit tests with a slow-dying stand-in (fail on the old code 3/3 each):
  `TestGuardRemovesCgroupOfASlowDyingVMM`, `TestRemoveWaitsOutASlowDyingProcess`, and
  `TestCgroupThatCannotBeRemovedIsReported`.
- Gate case `TestLeftDownNodeKeepsNoAttemptState` now uses a 512 MiB slow-dying stand-in
  launched by the real config-file launcher: 5/5 FAIL with the old guard script, 5/5 PASS
  with the fix. Sol's fixture: see the repair report.
- PLAN.md section 2.4 wording updated to the mechanism (populated / retry rmdir); no
  invariant changed. Operator guide, demo-oracles row and kb note updated.

## Pain points

`agent_work/pain-points/2026-12-23-slow-dying-stand-in-vmm.md` (added, resolved).

## Scripts

Reused `agent_work/scripts/sol-left-down.sh` (15 runs; works as documented, last-run
note updated) and `gate.sh`. A one-off wrapper to loop the gate case under the gate lock
stayed in `/tmp` (one `go test -run` line).

## Knowledge

`agent_work/kb/harness-gotchas.md` (the populated/EBUSY note: fixed, and how to reproduce
it without a VM); `docs/knowledge/operating-flamethrower.md` (guard behaviour and its
failure message); `docs/knowledge/demo-oracles.md` (left-down row: what holds the
running-VMM case).

## Questions

none — F1 is inside Item A's design; F2 is a separate unit of work already filed
(`agent_work/pain-points/2026-12-23-agent-property-gate-flake.md`).
