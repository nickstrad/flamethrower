# Confirm review of the strengthening repair round — Fable 5.2 — 2026-12-23

Branch / commits: `opus/strengthen`, confirmed at 3ba1607. Verdict: PASS, merged to `main`.

## What was done

- Confirmed the repair of my review's findings. Report:
  `/root/runs/flamethrower-2026-12-22/strengthen-confirm-report.md`; evidence logs in
  `/root/runs/flamethrower-2026-12-22/strengthenconfirm-evidence/`.
- Ran `agent_work/scripts/gate.sh main` at 3ba1607: `GATE: PASS`, coverage 31/31, 15/15
  and 15/15, pinned seeds included.
- M1: with the self-fence fix reverted in a scratch worktree the agent property failed 4
  of 4 independently seeded runs on the self-fence oracle, and the drain revert 2 of 2;
  restored, it passed at 15/15.
- M2: read `budgetContext` and both call sites; the stage and collect budgets put back
  on the wall clock were each caught; the green run reached `stage_timeout` and
  `stopped:collect_timeout`; a planted `context.WithTimeout` budget fails
  `agent_work/scripts/check-imports.sh` naming the line.
- Minors 3-5 read and accepted as fixed, including the heartbeat exception in minor 5.
- Changed no product or test code. Demos were not rerun; their verdicts are the builder's.

## Pain points

- Added `agent_work/pain-points/2026-12-23-mutation-repeat-replays-failfile.md` (fixed in
  this change).

## Scripts

- Changed `agent_work/scripts/model-mutations.sh`: passes `-rapid.nofailfile`, so each
  `--repeat` run draws its own cases; index line and "last run" updated in
  `agent_work/scripts/README.md`.
- Reused `agent_work/scripts/gate.sh` and `agent_work/scripts/check-imports.sh`.

## Knowledge

- Updated `agent_work/kb/agent-property.md`: the fence scenario reaches its region per
  run, not per case, and why the run is red either way; the replayed-repeat caveat.
- `docs/knowledge/`: none, no caller-facing contract was examined or moved.

## Questions

none
