# Follow-up batch, F1 confirm review — Fable 5.2 (reviewer) — 2026-12-23

Branch / commits: `opus/followups` at e1e3f8d (repair commits ffbc097, dbfe019, e1e3f8d);
this record commit on top; merged to `main` on PASS.

## What was done

- Ran Sol's `s4-left-down` fixture 12 times at e1e3f8d: 12 of 12 pass, a live VMM in the
  cgroup at every kill.
- Reverted ffbc097's two product files in a scratch worktree: the fixture failed 5 of 6
  and the gate case `TestLeftDownNodeKeepsNoAttemptState` 4 of 5, both with F1's
  signature. Restored: fixture 3 of 3, gate case 5 of 5. With only the old guard script,
  `TestGuardRemovesCgroupOfASlowDyingVMM` failed 3 of 3.
- Read the cleanup code and the gate case's harness; diffed the repair for scope.
- Full gate at e1e3f8d: `GATE: PASS` on the first run (31/31, 15/15, 15/15), so the F2
  exception was not needed.
- Verdict PASS; report `/root/runs/flamethrower-2026-12-22/followups-confirm-report.md`.

## Pain points

none — the fixture script, the gate and the worktree witness all worked as documented;
the one known trap (do not wrap the fixture in `flock`) is already in the script's header.

## Scripts

Reused `agent_work/scripts/sol-left-down.sh` (worked as documented; last-run note in
`agent_work/scripts/README.md` updated) and `agent_work/scripts/gate.sh`. The loop that
ran the gate case alone under the gate lock is one `go test -run` line and stayed in
`/tmp`.

## Knowledge

`agent_work/kb/harness-gotchas.md`: the gate case catches the old cleanup in most single
runs, not all (4 of 5 here), so a witness should run it several times.

## Questions

none — the three low observations in the report need no ruling; F2 is already filed in
`agent_work/pain-points/2026-12-23-agent-property-gate-flake.md`.
