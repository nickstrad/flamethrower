# Review of the strengthening build, steps 2–6 — Fable 5.2 — 2026-12-23

Branch / commits: `opus/strengthen`, reviewed at bb4f9b1. Verdict: findings, not merged.

## What was done

- Reviewed steps 2–6 against `/root/runs/flamethrower-2026-12-22/dst-tla-analysis.md`
  section 5. Report: `/root/runs/flamethrower-2026-12-22/strengthen-review-report.md`;
  evidence logs in `/root/runs/flamethrower-2026-12-22/strengthenreview-evidence/`.
- Ran `agent_work/scripts/gate.sh main` at bb4f9b1: `GATE: PASS`.
- Step 2: four mutations in a scratch worktree, two of them new, all caught.
- Step 3: the clock guard fails on a planted call and the drain revert is caught. A
  reverted a2 fix passed 2 of 5 runs of the agent property, which has no coverage
  verdict (finding 1). Stage and collect budgets are still wall-clock (finding 2).
- Step 4: a two-case run of both model profiles failed its coverage verdict and the
  gate's check rejected the log.
- Step 5: plan quotes checked against PLAN.md; `demo-s2` with the audit's column checks
  disabled printed `VERDICT: FAIL`; three broken gate checks failed the self-test.
- Step 6: `TestModelDriftGuard` failed on five kinds of drift planted in real source.
- Changed no product or test code. Demos s0, s1 and s3–s8 were not rerun.

## Pain points

- Added `agent_work/pain-points/2026-12-23-go-vcs-stamp-fails-in-scratch-worktree.md`.
- Met `agent_work/pain-points/2026-12-23-rapid-shrink-flaky-on-real-goroutines.md` again:
  the agent property's result under one mutation differs from run to run.

## Scripts

- Changed `agent_work/scripts/model-mutations.sh`: added the mutations
  `outcome-read-fault` and `publish-conflict`; index line and "last run" updated.
- Reused `agent_work/scripts/gate.sh`, `agent_work/scripts/gate-selftest.sh` (its case
  count in the index corrected to 21) and `agent_work/scripts/check-imports.sh`.
- The agent-property mutations were run by hand; a script for them is part of the repair
  for finding 1, so I did not add one.

## Knowledge

- Updated `agent_work/kb/agent-property.md`: the measured a2 catch rate at the default
  budget, and the wall-clock stage and collect budgets.
- `docs/knowledge/`: none — the review changed no contract.

## Questions

none — the findings are for the repair round, in the review report, and need no owner
decision.
