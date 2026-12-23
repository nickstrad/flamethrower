# Review of the follow-up batch (SOL-1 cleanup, cancel leg, GC lock re-check, promotions, rebuild ruling) — Fable 5.2 — 2026-12-23

Branch / commits: `opus/followups`, reviewed at c391876 (base `main` b6cda99). Verdict:
findings, not merged.

## What was done

- Reviewed items A–E against `/root/runs/flamethrower-2026-12-22/brief-followups.md`.
  Report: `/root/runs/flamethrower-2026-12-22/followups-review-report.md`; evidence in
  `/root/runs/flamethrower-2026-12-22/followupsreview-evidence/`.
- A: Sol's unmodified `s4-left-down` fixture failed 10 of 15 runs on the branch: the
  guard removes the attempt directory but its `rmdir` of the cgroup gets `Device or
  resource busy` while the killed VMM is still exiting (probe build, scratch worktree).
  With the fix reverted the fixture leaves both; the gate case fails with the wiring
  removed, but passes on today's guard because its stand-in VMM exits at once. `demo-s4`
  passed twice; its kill lands before a VMM exists.
- B: read the harness; `flamed` exits at `decide.after_intent` and `decide.after_result`,
  which bracket the result write, and the store is checked at the crash. 4/4 runs; a
  mutation (a 412 on the result write treated as an error) failed the three
  `after_result` cases.
- C: `TestGCStopsWhenItsLockIsLostMidRun_I14` 4/4 (stops after 32 of 160); fails with the
  single check restored.
- D: every promoted case 4–5 runs, all passing, in the gate it claims; the not-promoted
  reasons accepted. E and the scope check: confirmed by reading the diff.
- Gate at c391876: `FAIL` once (the agent property's coverage verdict), `PASS` once.
  The flake is on `main` too (8 independent runs there, 2 failures).
- Changed no product or test code.

## Pain points

- Added `agent_work/pain-points/2026-12-23-agent-property-gate-flake.md`.
- Added `agent_work/pain-points/2026-12-23-sol-fixture-takes-the-gate-lock.md`.
- Met `agent_work/pain-points/2026-12-23-mutation-repeat-replays-failfile.md` again (four
  `main` runs only replayed one failure's fail file).

## Scripts

- Added `agent_work/scripts/sol-left-down.sh` (indexed in
  `agent_work/scripts/README.md`): Sol's fixture against the current tree, N runs, with
  cleanup by recorded ID.
- Reused `agent_work/scripts/gate.sh` (two runs) and `agent_work/scripts/kvm-smoke.sh`.

## Knowledge

- Appended to `agent_work/kb/harness-gotchas.md`: an empty `cgroup.procs` does not mean
  the cgroup can be removed; wait for `populated 0`.
- `docs/knowledge/` unchanged: the review settled no contract. `docs/knowledge/demo-oracles.md`
  still says the left-down row holds; the repair should correct or earn it.

## Questions

none — F1 is repair work for the builder, not an open question; the gate flake is filed
as a pain point with the fix wanted.
