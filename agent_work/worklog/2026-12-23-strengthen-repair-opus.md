# Strengthening build, repair round (Fable review findings) — Opus 5.5 — 2026-12-23

Branch / commits: `opus/strengthen`, on top of Fable's a0b3069; the commits after it on
the branch (`git log a0b3069..opus/strengthen`). Report:
`/root/runs/flamethrower-2026-12-22/strengthen-repair-report.md`.

## What was done

- M2: the grant's stage and collect budgets run on the node's `Clock` (`budgetContext`
  in `internal/agent/clock.go`, used by `runGrant`); `clock.go`'s comment corrected;
  `check-imports.sh` fails on any other `context.WithTimeout`/`WithDeadline` in
  `internal/agent` (call deadlines allowlisted by name). `TestBudgetContextRunsOnTheClock`
  and the agent property's `hangGet`/`hangPut` faults reach `stage_timeout` and
  `collect_timeout`; `checkBudgets` fails a hold that outlives its budget.
- M1: the agent property runs three subtests of scenario actions that force every region
  Fable listed, and `agentCoverageVerdict` fails the test on a miss and prints the line
  the gate now reads (15/15). `model-mutations.sh` gained the agent mutations and
  `--repeat`; a2, drain, stage-wallclock, collect-wallclock and selffence-wallclock were
  each caught 3 runs out of 3.
- Minors 3-5: the model-change rule covers the control coverage list, the drift guard and
  the agent coverage list (gate self-test case added); the drift scanner fails on a crash
  point or state constant it cannot read (negative test); a disruption that did not happen
  no longer relaxes the retry's reply check, except for heartbeat (duplicate seq is stale
  by design).

## Model changes

Follows PLAN.md section 2.4 (the agent enforces stage, run and collect "locally with its
monotonic timer"; self-fencing; drain; fencing) for the agent property's new oracle and
coverage list, and PLAN.md section 2.3 / I8 (a duplicate call gives the same answer) for
the stricter retry check in `model_disrupt_int_test.go`; heartbeat stays lenient because
PLAN.md section 2.4 makes a repeated seq stale. The control model's transitions are not
changed; `model_drift_test.go` changed only its scanner, `model_int_test.go` only a
comment.

## Pain points

Updated `agent_work/pain-points/2026-12-23-mutation-run-shares-the-tree.md`: the 25-minute
agent mutation run in the main checkout blocked every other agent-side test meanwhile.

## Scripts

Changed `agent_work/scripts/check-imports.sh` (budget rule), `agent_work/scripts/gate.sh`
(reads the agent coverage line), `agent_work/scripts/check-agent-work.sh` (MODEL_FILES),
`agent_work/scripts/gate-selftest.sh` (coverage-list case, 22 cases),
`agent_work/scripts/model-mutations.sh` (agent mutations, `--repeat`, `MUTATION_LOGS`, a
failure-line grep that works for both packages); added `agent_work/scripts/run-demos.sh`
(the demos one after another, with a verdict summary); index lines updated in
`agent_work/scripts/README.md`.

## Knowledge

Updated `agent_work/kb/agent-property.md` (shape, budgets, the rate before and after) and
`agent_work/kb/control-model-properties.md` (the strict retry check and its heartbeat
exception; the scanner's refusals). `docs/knowledge/` unchanged: no caller-facing contract
moved (`budgetContext` is internal to the agent).

## Questions

none
