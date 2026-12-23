# UX work guide (how work is given to Flamethrower) — Opus 5.5 — 2026-12-23

Branch / commits: `docs/ux-work-guide` from b6cda99 (worktree
/root/Software/flamethrower-uxdoc); documentation and agent_work only, no product code,
STATE.md untouched by instruction.

## What was done

Wrote `docs/ux-work-guide.md`, a guide for people submitting work: the pieces, preparing
inputs and sizing, submitting, the lifecycle and charging, watching (`job get`, `wait`,
`history`, `logs -f`, `top`, `ls`), results and failure, cancel and drain, a full worked
example (demo-s2's `sum-a`), and 22 rough edges. Linked from README's document table.
Every command and output in the guide was taken from a live run on vm-1 (flamed plus one
agent on an isolated schema and bucket prefix), which `agent_work/scripts/ux-walkthrough.sh`
reproduces; it was run twice, the second time from its final location, and cleaned up after
itself. Facts not exercised live (late success, dispatch_limit, LOST charging, drain hand-back
past 60 s, the 10-minute `submit --wait` bound, GC deleting losing attempts' logs) were taken
from the code (`internal/cli`, `internal/control`, `internal/domain`) and PLAN.md section 2.

## Pain points

`agent_work/pain-points/resolved/2026-12-23-readme-status-stale.md`. The product's own UX friction is
the guide's rough-edges section, not pain points: it is behaviour, not tooling that slowed
the work.

## Scripts

Added `agent_work/scripts/ux-walkthrough.sh` (index line in `agent_work/scripts/README.md`);
reused `scripts/lib-demo.sh` for the isolated cluster and PID-recorded cleanup.

## Knowledge

none — the guide is user documentation under `docs/`; it restates contracts already in
`docs/knowledge/operating-flamethrower.md` and `guest-contract.md` and adds no new
environment fact or package contract.

## Questions

none — the rough edges are recorded in the guide for Nick to weigh; none blocks anything.
