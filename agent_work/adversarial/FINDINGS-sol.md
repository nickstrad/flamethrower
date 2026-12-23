# Sol property-breaking campaign

Seat: Sol · 2026-12-23. Base: `e8d35f89a3e6a404ae2d8c8ddc8b25d228db8dc6` (`opus/build`).
Product code is unchanged. Owned clone: `/root/Software/flamethrower-adv-sol`, branch `sol/adversarial`.

| Slice | Cases / executed variants | Baseline | Status | Findings / leads |
|---|---|---|---|---|
| 0 | four preflight variants; paired keys, component mutations, bounds; static/import controls | e8d35f8 | clean | none |
| 1 | real-file drive boundaries + empty tree; both launchers fixed outputs and SIGKILL before record; classify table | e8d35f8 | clean | none |
| 4 | delayed claim/takeover, stale calls; six late-success/cancel orders with lost reply; node left down | e8d35f8 | tested (rerun in progress) | [SOL-1](#sol-1) |
| 5 | s5-placement; s5-endpoints (x86 only) | e8d35f8 | planned | none yet |
| 6 | s6-prefix; s6-follow | e8d35f8 | planned | none yet |
| 8 | s8-admit; s8-reserve | e8d35f8 | planned | none yet |

## Verified breaks

### SOL-1

**Major · slice 4: a left-down agent retains its attempt directory and empty cgroup after its job finishes elsewhere.**

Contract: PLAN.md §8 slice 4 oracle: “no VMM process and no attempt directory or cgroup is left on any node, including the one left down.” §2.4 promises startup cleanup; that weaker promise succeeds.

Reproduce: from the clone root after the setup below, run `bash agent_work/adversarial/sol/run.sh s4-left-down 731`. The fixture starts the real agent, observes a VMM before SQL command_started, verifies the launcher PID identity/cwd, SIGKILLs that exact recorded PID, and leaves that agent down while a survivor finishes its job. It inventories local paths before restarting the original node.

Expected: no VMM, attempt directory or attempt cgroup on the left-down node at queue quiescence. Observed: VMM is gone and cgroup.procs is empty; output.drive, input.drive, log, launcher files and the empty attempt cgroup remain until restart. The survivor output is correct and the process-only node gets zero grants. Restart removes the directory.

First run: job `ddc4e8c2bb1e43fea0679dc5627309f9`, attempt `01a2a19d212a72ccb7b522fe27ed15d5`; preserved in `sol/evidence/s4-left-down.log` and `sol/evidence/left-down-original.json`. Fresh-state confirmation pending.

Fix direction: provide independent local cleanup for a dead agent, or have the planner explicitly narrow the left-down cleanup promise; do not conflate cgroup emptiness with directory removal.

## Leads

None yet.

## Reproduction setup

From the clone root: `FLAME_PG_PORT=35432 FLAME_S3_PORT=38333 docker compose -p flamethrower-adv-sol up -d --wait`, wait for S3 to answer, then `GOMAXPROCS=2 GOFLAGS=-p=2 make -s build images`.
Case invocation: `bash agent_work/adversarial/sol/run.sh <case-id> 731`. Each case is selectable; exit 77 denotes an unimplemented/unrun variant, never a clean verdict. VM cases take the host gate; launchers take standard slots.

## Elevation proposals (Nick decides)

Pending completed cases.
