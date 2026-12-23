# Strengthen step 5 (harness oracles, negative legs) — Sonnet 5.6 — 2026-12-23

Branch / commits: worktree `agent-a0f5752af1af66b39` from 2b8d091, uncommitted (the
coordinator integrates).

## What was done

Audited `demo-s0` to `demo-s8` against PLAN.md section 8 (65 rows,
`docs/knowledge/demo-oracles.md`): 26 were weaker and 7 missing; 3 remain weaker and 1
missing, each a filed question or a recorded next step. Strengthened the demos and added
negative legs; `flame debug audit` now compares every spec and result column, and
`flame debug bucket-cat` lets demo-s6 concatenate segments itself (both harness-only Go,
`internal/cli`). Factored the gate's log checks into `gate-checks.sh` and added
`gate-selftest.sh`. Demos s0 to s4 and s6 to s8 printed `VERDICT: PASS`; s5 and the
unjailed s8 printed `PENDING`.

## Pain points

`agent_work/pain-points/2026-12-23-adversarial-findings-on-unmerged-branch.md`.

## Scripts

Added `agent_work/scripts/gate-checks.sh` and `agent_work/scripts/gate-selftest.sh`;
`agent_work/scripts/gate.sh` now sources the former; index updated in
`agent_work/scripts/README.md`. Shared demo helpers went into `scripts/lib-demo.sh`.

## Knowledge

`docs/knowledge/demo-oracles.md` (new), `docs/knowledge/operating-flamethrower.md` (audit
columns, `bucket-cat`), `docs/knowledge/README.md`, `agent_work/kb/harness-gotchas.md`.

## Questions

`agent_work/questions/2026-12-23-slice4-left-down-cleanup.md`,
`agent_work/questions/2026-12-23-demo-s4-upload-kill.md`,
`agent_work/questions/2026-12-23-preflight-info-rows.md`. The slice 4 cancel leg stays in
`agent_work/questions/2026-12-23-deferred-review-minors.md` (A1).
