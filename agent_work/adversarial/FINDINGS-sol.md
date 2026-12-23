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

## Slices 2/3/7 (reassigned lane)

Sol/Codex · 2026-12-23. **Tested product:** landed main
`2b8d091b6e3b6ce64f303e54a8ffedbd39604a6d`. No product source changed.

| Slice | Cases / executed variants | Baseline | Status | Findings / leads |
|---|---|---|---|---|
| 2 | s2-submit: real ADMITTING barrier, tag move, explicit-default/conflicting resends, lost original reply, one real grant/execution and output; s2-decide: two distinct eligible successes, persisted-result barrier/lost reply/retry; s2-store: distinct conditional bodies/restart, bounded retries/whole-call deadline, cache overlap/cap/eviction pressure/short-fill retry | 2b8d091 | clean | none |
| 3 | s3-repair: two siblings on one session, actual durable stages, blocked outcome reads, two LOST/unsettled grants, exactly one charge/two dispatches each, same job through submit and both finalization crashes, never-accepted control; s3-expiry: ±1 µs/exact, duplicate/omitted beat and healthy absolute deadline; s3-backlog: lost claim replay, D23, reservations, real-agent bounded drain | 2b8d091 | clean | none |
| 7 | s7-pages: real 1000-key page, independent inventory, abandoned partial/no-object grants, two rebuilds/new epoch, valid old outcome refused unknown_attempt, isolated new winner; s7-gc: both lock orders, live upload/expiry, exact blob/loser/old-epoch deletion sets, protected bytes/empty repeat; s7-damage: four truncated disposable copies and restored controls | 2b8d091 | leads-only | [L237-1](#l237-1) |

### Case verdicts and reproduction

From this clone root, use the owned Compose/build setup in README, then
`SOL237_RACE=1 bash agent_work/adversarial/sol/run.sh CASE 731`. Every named case ran; no requested
x86 variant is unrun. The helper compiles automatically. `s2-store` restarts only
Compose project `flamethrower-adv-sol`, created by this campaign on 35432/38333.
Do not share that private endpoint while running the case.

| Case | Verdict | Final evidence under sol/evidence/237/ |
|---|---|---|
| s3-repair | PASS | replay-s3-repair.log, s3-repair.json: blocked reads observed; both losses charge exactly once; same durable job survives submit.after_spec → decide.after_intent → startup decide.after_result with identical result bytes; 3 accepted specs/results audited |
| s3-expiry | PASS | replay-s3-expiry.log: all three microsecond boundaries, duplicate and omitted grants; duplicate seq throughout healthy heartbeats cannot extend the absolute deadline |
| s7-gc | PASS | replay-s7-gc.log, s7-gc.json: explicit maintenance-lock refusal in both directions; upload accepted while maintenance owns the lock; first DELETE after parsed URL expiry; exact 3-key dry/deleted sets; all protected bytes survive; empty second plan |
| s7-pages | PASS | replay-s7-pages.log: first page exactly 1000 plus cursor; independently constructed two-row projection unchanged across two rebuilds; old valid outcome yields unknown_attempt and no result; new winner/output/digest match the new attempt |
| s2-decide | PASS | replay-s2-decide.log: stored winner read before first reply release; other definite reply, retry and confirmed row agree byte for byte; distinct output bytes/digests |
| s2-store | PASS | replay-s2-store.log: winner bytes/one key after owned restart; 503/412/retry counts and 80 ms whole-call deadline; cache reserves 96/96 including two fills and pin, refuses extra fill, evicts only a released entry, retries truncated HTTP download |
| s2-submit | PASS | replay-s2-submit.log, submit-window-final.log, s2-submit.json: 10 rapid ADMITTING histories plus real spec PUT held after persistence; moved tag; original reply lost; one spec/job/grant/execution; same job output and audit verified; independently packed original fixture hash equals retrieved tar/result digest (submit-fixture-hash.json) |
| s3-backlog | PASS | replay-s3-backlog.log, s3-backlog.json: invocation/response/persistence history, immutable claim replay, D23 stop, reservation totals, conservative bound printed before backlog; only ineligible job remains pending with no_eligible_node before cleanup cancel |
| s7-damage | LEAD | replay-s7-damage.log, s7-damage.json: every damaged audit fails, malformed spec inserts no row, malformed result projects PENDING; every restored control audits clean; administrative policy remains unspecified |

**Tally: 9 cases; 8 PASS, 1 LEAD, 0 VERIFIED BREAK, 0 NOT REACHED.**
The repaired ordered replay used fixture commit
`5a10fbf555f1e8769a88a76088867c23dc22e812`, with `SOL237_RACE=1` for all Go overlays.
A final same-job real ADMITTING-window supplement reran s2-submit at
`d416533` (full SHA in replay.tsv; includes the independent original-fixture hash check); other case code is identical to 5a10fbf.
`ordered-replay.tsv` preserves the single-revision run; `replay.tsv` records the
strongest executed revision per case. Product SHA is identical throughout.

### Verified breaks (reassigned lane)

None. The earlier SOL-1 and L5-1 above belong to the original lane/base and are not
reassigned findings or claimed reruns on this repaired target.

### Leads (reassigned lane)

#### L237-1

**Slice 7 · administrative handling of unreadable durable documents needs a policy.**
Reproduce `bash agent_work/adversarial/sol/run.sh s7-damage 731`. In separate fresh
copies, truncate output.tar, outcome.json, spec.json or result.json to half its bytes.
Rebuild exits 0 in every variant. Damaged output/outcome leave a SUCCEEDED projection,
but audit exits 1 identifying bad winner data. A damaged spec is reported unreadable
and inserts no row; a damaged result is reported unreadable and inserts PENDING.
Audit rejects both. Restoring the independent inventory and rebuilding restores a
passing audit for every variant.

This does not reproduce a healthy verified winner with wrong bytes: audit detects the
damage. PLAN's administrative corruption policy is unspecified, so this remains a
lead with no severity. Planner direction: decide whether unreadable documents require
a nonzero rebuild exit and whether serving a partial projection is allowed.

### Evidence and limits

Initial invalid proxy/read-limit/backlog trials and the first independent review's
fixture FAIL are preserved. The first replay's affected PASS assertions were withdrawn,
then strengthened and rerun; only the repaired evidence above supports final verdicts.
Fresh independent Sonnet confirmation returned NITS: all blocking gaps and smaller
repairs confirmed, no remaining false oracle or material overclaim. Verbatim verdict:
review-confirmation.md. Launch/revision metadata nits are clarified in versions.json.
L237-1 is filed in agent_work/questions/2026-12-23-sol237-corrupt-rebuild-policy.md. No product defect was
inferred from an invalid trial. No product repairs, Pis, power actions, reboots, host
disk filling, shared-service restarts or deterministic simulation testing. Tests use
real PG/S3/HTTP/files/processes; injected clocks inspect SQL time predicates only.

All Go overlays ran under -race; rapid families ran 10 checks (each lease boundary
separately). Fixed cache/rebuild checks ran once per case. The
backlog's bound is conservative (all possible dispatch budgets); 90-second per-job waits
also bound the harness. This is finite case coverage, not a universal proof of liveness.
Service digests and SHA conventions are in versions.json.

The standard scoped gate is explicitly PENDING(test-int), because its restart target
hardcodes shared services. Owned integration validation through validate237.sh passed: 8 explicitly allowlisted
skips, none unexpected; it does not turn that earlier gate log into a full PASS.

Mutation checks use scratch Go overlays only: pagination removal, allowing pinned
entries to be evicted, and removing the cache reservation cap each trigger their
intended assertion. See mutation-pages.log and mutation-cache-*.log. Product files
remain unchanged. Both cache mutants fail at the first pressure check; the later
eviction leg was not separately mutated. Provenance is in mutation-provenance.json.
The old charges_stable=0 field describes only the outage; exact post-recovery counts
are the decisive once-only charging oracle.

### Proposed elevation (Nick decides)

- CI: retain microsecond lease/absolute-deadline checks, including duplicate and omitted heartbeats.
- CI: retain the after-persistence result reply-loss family and ADMITTING-window submit replay on PG/SeaweedFS; immutable identities must survive uncertainty.
- Shared harness: retain real page crossing with an independent rebuild inventory and valid stale outcomes; avoid vacuous old-Complete refusals.
- Make target: retain owned-store restart, total call deadline, cache reservation/eviction pressure and truncated HTTP fill; avoid shared restarts.
- Planner: settle L237-1 before making corruption recovery exit status a CI oracle.

Closeout: cleanup removed 32 recorded runtime directories, 25 empty owned cgroups and
the private services/volumes, with unrelated named runs accounted for. See cleanup.json.
