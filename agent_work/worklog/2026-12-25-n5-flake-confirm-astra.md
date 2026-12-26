# n5-flake confirm review — Astra — 2026-12-25 UTC

Branch `completeness/n5-flake`, reviewed head `b68bb10`, first review `cd6f20b`.

## What was done

Checked the repair against all three findings and ran the gate at the reviewed head.
Used the original fence witness, real Go failure logs and scratch agent mutations.
The report and evidence live beside this worktree in `n5-flake-confirm.md` and
`n5-flake-confirm-evidence/`.

## Pain points

None added. The shared gate-lock queue is already documented.

## Scripts

Reused the gate, its selftest, the repeat driver and the model mutation driver.
The evidence directory keeps the confirm run commands and the additional probes.

## Knowledge

None added. The report records a correction needed to the existing agent-property note
about when eviction and supersession observe a VM.

## Questions

None. The confirm report records the review decision.
