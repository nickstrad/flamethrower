# The gate failed healthy code: the disruption model missed a required region by luck

Reporter: Opus 5.5, chunk disrupt-coverage, 2026-12-26 (the failure was Astra's, in the
gate on chunk `n1`, 2026-12-26).
Area: tooling

What happened: Astra's gate on `n1` (head d5d4e75, a branch that does not touch
`internal/control`) failed with `MODEL COVERAGE TestModelControlPlane_Disruptions: 14/15`,
`never reached: disrupt: fault GetStream`
(`/root/runs/flamethrower-completeness-build-2026-12-25/n1-review-evidence/gate-detail/test-int.log`).
Chunk `n5-control`'s repair had hit the same kind of miss on `crash complete.after_charge`
the day before and raised one draw weight (514113e). Measured over 40 seeded runs on main
at 1217810, those two regions averaged 5.1 and 4.6 hits a run with a minimum of 1, so a
gate missed one about once in 50 runs.
Cost: a red gate on a healthy branch, a review finding, and a chunk to chase it.
Workaround: rerun the gate once and record it.
Fix wanted: make the generator reach every required region by construction, and measure
the margins over many seeds instead of trusting one green run.

Resolved: af40254 — the cause was `makeBusy` (`internal/control/model_int_test.go`):
its scenario claim rarely got its own job granted, so complete-busy and evict-busy rarely
made a call. makeBusy now takes the node over when only an empty node would serve the
caller, and the disruption callers take any fresh grant; the outcome written before a
call disrupted on GetStream is a success, and before a `complete.after_charge` crash a
failure. Over 40 runs after: every required region in every run, GetStream min 8 (mean
18), after_charge min 19 (mean 31), thinnest `crash loss.before_charge` min 3 (mean 8.2,
about 1 in 3,600). `agent_work/scripts/model-margins.sh` measures it; every run's log
now has a `MODEL MARGINS` line. Numbers and method: `agent_work/kb/control-model-properties.md`.
