# Sol property-breaking campaign

Seat: Sol · 2026-12-23. Base: `e8d35f89a3e6a404ae2d8c8ddc8b25d228db8dc6` (`opus/build`).
Product code is unchanged. Owned clone: `/root/Software/flamethrower-adv-sol`, branch `sol/adversarial`.

| Slice | Cases / executed variants | Baseline | Status | Findings / leads |
|---|---|---|---|---|
| 0 | `s0-preflight`, `s0-keys`: four preflight variants and published SDK selection; paired keys, component mutations, bounds; static/import controls | e8d35f8 | clean | none |
| 1 | `s1-drive`, `s1-classify`: real-file drive boundaries, extraction and empty tree; both launchers fixed outputs, pre-record SIGKILL, exact slot reacquisition; classify table | e8d35f8 | clean | none |
| 4 | `s4-handoff`, `s4-cancel`, `s4-left-down`: delayed claim/takeover and stale calls; six late-success/cancel orders through Service and CLI with lost replies; node left down | e8d35f8 | tested | [SOL-1](#sol-1) |
| 5 | `s5-placement`, `s5-endpoints`: cold delegated service and VMM cgroup, x86 claims while ARM pending, impossible ARM refused; immediate 503 and 5 s stalled GET with live deadline/heartbeats, then recovery | e8d35f8 | leads-only | [L5-1](#l5-1) |
| 6 | `s6-prefix`, `s6-follow`: binary segment/cap boundaries and empty flushes; lost durable S3 reply; exact real-console cap−1/cap/cap+1 outcomes; follower/retry raw captures and live/quiescent telemetry | e8d35f8 | clean | none |
| 8 | `s8-admit`, `s8-reserve`: burst 2/refill boundary, refused IDs absent, retry and established work; 4 KiB reserve/job thresholds with fresh heartbeat/claim observations; jailed sdk/config-file recovery | e8d35f8 | clean | none |

## Verified breaks

### SOL-1

**Major · slice 4: a left-down agent retains its attempt directory and empty cgroup after its job finishes elsewhere.**

Contract: PLAN.md §8 slice 4 oracle: “no VMM process and no attempt directory or cgroup is left on any node, including the one left down.” §2.4 promises startup cleanup; that weaker promise succeeds. `scripts/demo-s4.sh` explicitly excludes the left-down agent from its host cleanup loop. This finding identifies the existing mismatch between the stronger slice oracle and startup-only cleanup; it is not a surviving VMM or lost accepted job.

Reproduce: from the clone root after the setup below, run `bash agent_work/adversarial/sol/run.sh s4-left-down 731`. The fixture starts the real agent, observes a VMM before SQL command_started, verifies the launcher PID identity/cwd, SIGKILLs that exact recorded PID, and leaves that agent down while a survivor finishes its job. It inventories local paths before restarting the original node.

Expected: no VMM, attempt directory or attempt cgroup on the left-down node at queue quiescence. Observed: VMM is gone and cgroup.procs is empty; output.drive, input.drive, log, launcher files and the empty attempt cgroup remain until restart. The survivor output is correct and the process-only node gets zero grants. Restart removes the directory.

First run: job `ddc4e8c2bb1e43fea0679dc5627309f9`, attempt `01a2a19d212a72ccb7b522fe27ed15d5`; preserved in `sol/evidence/s4-left-down.log` and `sol/evidence/left-down-first-observation.json` (recovered from that preserved stdout). Fresh-state confirmation: job `1e32ee80504c45fea9dd729c41cb9f0a`, attempt `01a2a19dcc8976c8a5b16f660406fed4`, schema/prefix `sol_975500b7f982`; see `sol/evidence/s4-left-down-rerun.log` and `sol/evidence/left-down-sol_975500b7f982.json`. The completed final replay at test revision `b3d6e47` returned exit 1 on this contradiction after recording the host inventory and verifying restart cleanup; see `sol/evidence/replay-s4-left-down.log` and `sol/evidence/replay.tsv`.

Fix direction: provide independent local cleanup for a dead agent, or have the planner explicitly narrow the left-down cleanup promise; do not conflate cgroup emptiness with directory removal.

## Leads

### L5-1

**Lead · non-timeout staging errors are labelled stage_timeout.** `s5-endpoints 731` returns 503 for advertised blob GETs for five seconds while control remains available. Both dispatches can fail within about 0.6 seconds, each labelled `stage_timeout`, with a fixed nine-minute absolute attempt deadline. Heartbeats advance and a fresh job succeeds after restore. Evidence: `sol/evidence/endpoints.json`; first stricter fixture is preserved in `s5-endpoints-first.log`. PLAN.md §4.1 row 3 describes an exhausted stage budget; the contract does not specify a separate transient-fetch reason, so this is not counted as a verified break. A planner should clarify the diagnostic reason. Finite attempts becoming terminal FAILED is not alleged to violate progress.

## Reproduction setup

From the clone root: `FLAME_PG_PORT=35432 FLAME_S3_PORT=38333 docker compose -p flamethrower-adv-sol up -d --wait`, wait for S3 to answer, then `GOMAXPROCS=2 GOFLAGS=-p=2 make -s build images`.
Case invocation: `bash agent_work/adversarial/sol/run.sh <case-id> 731`. Every named lane case is implemented and was exercised. `s4-left-down` exits 1 when SOL-1 reproduces; other successful cases exit 0. `bash agent_work/adversarial/sol/run-all.sh 731` serializes the lane and distinguishes that known break from an unexpected fixture failure. VM cases take the host gate; launchers take standard slots.

## Evidence scope and limits

All 13 named cases completed in the final sequential replay at test revision `b3d6e47`: 12 PASS and one verified SOL-1 contradiction. No in-lane case was unreached. x86 only; no ARM/emulation/Pi execution, power actions or DST. The endpoint stall lasts five seconds and checks a live fixed deadline; it does not wait through the full absolute deadline. Expired-Release semantics remain open with the planner.

The independent Sonnet review and fresh confirmation both returned NITS and supported SOL-1 and L5-1. The confirmation's remaining closeout nits are now backed by the completed replay, explicit published-default preflight output and broader final named-run audit. No independent PASS verdict is claimed. Initial incorrect fixture observations remain in explicitly named logs/pain points; they count as neither breaks nor clean variants. The first replay had 10 PASS, SOL-1, and two invalid fixture observations; its repaired successor has no unexpected failures.

The log-cap test binary uses a Go overlay for an independent raw console tee and the existing LogCapBytes knob, with product files untouched. Exact cap fixtures use a real trailing-block I/O barrier; normal follower fixtures include all boot bytes. Rapid controls run 20 bounded histories each; the four overlay packages also passed the race detector. Runtime versions and SHA conventions are in `sol/evidence/versions.md`.

Initial named-run audits did not inventory Astra; the repaired replay's per-signal audit includes it and stdout-log identity. Final receipts show Opus, Pi setup, lab-tools and Astra already complete, with no active named run. Owned fixture processes, private services/volumes and recorded runtime directories were cleaned up; commands recreate fresh state.

## Elevation proposals (Nick decides)

- CI: add the paired-key and real-file drive boundary overlays to the fast property gate; they pin exact component and logical-record boundaries.
- CI: add delayed-claim takeover and LOST/ABANDONED cancel races, including CLI lost-reply replay, to the real PG/SeaweedFS budget; terminal truth and reservations must agree.
- CI: add the left-down host inventory assertion after the planner settles the cleanup promise; the current demo checks only live-node cleanup.
- Shared fixture: retain the independent raw console tee and real trailing-block barrier for exact log cap/outcome checks; boot messages cannot be inferred from job stdout.
- Make target: add the three-request refill and 4 KiB private-filesystem threshold probes to a short, serialized x86 resiliency target; keep ARM explicitly separate.
