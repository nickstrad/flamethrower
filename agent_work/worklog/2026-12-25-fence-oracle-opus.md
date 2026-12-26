# Completeness chunk fence-oracle — Opus 5.5 (builder) — 2026-12-25 UTC

Branch / commits: `completeness/fence-oracle`, cut from `completeness/n5-flake` at
b68bb10: 0eb3b1c (the per-clock-step allowance, its witness, the pinned seed) and the
commit that adds this file (kb, pain point, question, script index lines). Not merged.
Brief: `/root/runs/flamethrower-completeness-build-2026-12-25/fence-oracle-brief.md`;
report `fence-oracle-report.md` and evidence `fence-oracle-evidence/`, all in that directory.

## What was done

- Verified the orchestrator's diagnosis of Actions run 51859208543 before fixing it: a
  deterministic witness (`internal/agentprop/selffence_oracle_test.go`,
  `TestSelfFenceOracleSecondCallAtOneClockTime`) puts a VM late for the first time at an
  action's last clock step and calls the oracle again at that clock time, as `w.check()`
  does. On b68bb10 it fails with the red run's exact message ("still running 8.75s after
  the last accepted heartbeat (SelfFence 8s)"); after the fix it passes. The diagnosis
  holds as written.
- The fix (test code only): `checkSelfFence`'s memory is `fenceAllowance`, keyed on the
  clock time. A call at an unchanged clock time reports nothing and keeps the allowance; a
  VM late at two distinct clock steps fails as before. `TestSelfFenceAllowanceIsPerClockStep`
  is the bookkeeping's table (eight cases, the tight ones included).
- Seed 16375349014140196050 (drain group) joins `make test-seeds`; `gate_seed_check` now
  wants one PASS line per seed (a test named twice in `GATE_SEED_TESTS` must pass twice),
  with a selftest leg for one of two seeds failing.
- Verified: the property ten of ten at 15/15; the three seeds; `a2-selffence` caught 4 of
  4 full-property runs (each at 9 s: the second clock step); the edge witness's fence
  cases under the mutation and on healthy code; the gate. Numbers and paths in the report.
- No product code, no coverage requirement, no case count, no retry changed.

## Pain points

`agent_work/pain-points/resolved/2026-12-25-selffence-oracle-same-clock-call.md` — the red
run's signature, so the next agent recognises it, resolved by this change. Nothing else
hurt beyond queueing for the gate lock, which is already filed
(`2026-12-25-gate-lock-queue-starves-short-runs.md`).

## Scripts

Changed: `gate-checks.sh` (`GATE_SEED_TESTS` lists the drain group twice;
`gate_seed_check` counts PASS lines per seed), `gate-selftest.sh` (the second drain PASS
line in the canned logs, and a leg for one of two seeds failing), `gate.sh` (comment names
both agent seeds); index lines and last-run notes updated for those, and for
`agentprop-repeat.sh` and `model-mutations.sh`, which were reused unchanged. The scratch
chain that ran them is one-off and stays out of the repo.

## Knowledge

`agent_work/kb/agent-property.md`: "A VM can start while the agent is self-fenced" now
says the allowance is per clock step and why, and "Seeds reproduce draws, not
interleavings" says a pinned seed guards the draws, not the timing (the red seed passes on
vm-1). `agent_work/kb/README.md` index line updated. No `docs/knowledge/` change: no
package contract moved.

## Questions

`agent_work/questions/2026-12-25-claim-loop-starts-grants-while-self-fenced.md`
(`planner`): whether the claim loop should refuse to start grants while self-fenced,
which would close the window the oracle's allowance exists for. Indexed in
`agent_work/questions/QUESTIONS.md`.

## Diagrams

none — test code, Makefile seed target and workbench scripts only; no process, store,
route, trust boundary or package responsibility moved.
