# Strengthening plan steps 2, 4 and 6 (and integration of 3 and 5) — Opus 5.5 — 2026-12-23

Branch / commits: `opus/strengthen` from `main` 2b8d091; SHAs in
`/root/runs/flamethrower-2026-12-22/strengthen-report.md`.

## What was done

- Step 2: the control-plane model property draws disruptions
  (`internal/control/model_disrupt_int_test.go`): a fault on any store operation a
  modelled call reaches (Get, GetStream, Head, CreateIfAbsent, PresignGet; fail or
  lose-reply; 1st-3rd matching call), or a crash at any of the six control crash points
  (in process: the Service's CrashFunc panics, the test restarts the Service). The call
  is retried and the reaper ticks; the state must equal the undisturbed model. A
  disturbed call's own answer must be ok, infra, a crash, or the retry's definite answer.
  `TestModelControlPlane_Disruptions` runs this as a named case.
- Step 4: coverage as a verdict (`model_coverage_int_test.go`): each profile fails unless
  it reached every state the code declares and the named events. The gate prints the
  `MODEL COVERAGE` lines and fails on less than all. The old generator never reached a
  winning late success or a dispatch-limit failure, even at 60 cases. Scenario actions
  (`late-success`, `dispatch-limit`, `cancel-running`, `makeBusy`, `evict-busy`,
  `complete-busy`) now reach them, and every required event has a margin.
- Step 6: `TestModelDriftGuard` (`model_drift_test.go`) reads job, attempt and node
  states, crash points, `objstore.Op` and `control.Store` methods from the source, and
  fails when the model has not accounted for one, or still names one that is gone.
  `check-agent-work.sh` fails a change to the model files whose work log has no
  `## Model changes` section citing PLAN.md section 2.2, 2.3 or 2.4.
- Mutation evidence: `agent_work/scripts/model-mutations.sh` (results in the report).
- Integration: steps 3 and 5 came from subagents. Their merge needed demo-s3 to crash at
  the two new agent crash points (112c7cd). The final gate then failed once on
  agentprop's self-fence oracle, which is fixed in the test (2af798c; see the kb entry).
  The gate after that failed under `-race` in `TestServeLockLossIsDetected_I14`, which
  is unchanged from main: it called `Lock.Check` while its own `Watch` goroutine used the
  same pgx connection. On main's code, 20 runs under `-race` report races. The test now checks before
  and after `Watch`, never during, as flamed does. No product change.

## Model changes

The model's semantics (`model.decide`, `publish`, `settleFailure`, `lossPath`, `reaper`,
`claimOrder`, `grant`, Release, heartbeat and register logic) are unchanged; they follow
PLAN.md section 2.3 (Decide, loss path, Complete) and section 2.4 (Claim, heartbeat,
Release, sessions). What changed around them: the disrupt action, which asserts the
section 2.3 rule that an attempt is charged only after its outcome was checked (a
disturbed call plus its retry equals the undisturbed call); new statistics; scenario
actions that call the existing checked paths (section 2.4 Claim and Release at the
dispatch limit, D10; section 2.3 late success, D11; cancel of a running attempt with
stop_requested, section 2.4). `doClaim` now matches grants to the model's order by job
ID, because a replayed claim answers in replay order, not D23 order (section 2.4,
Claim). It still requires D23 order for a claim that was not disturbed.

## Pain points

- `agent_work/pain-points/2026-12-23-mutation-run-shares-the-tree.md`: I ran property
  tests while `model-mutations.sh` had a mutation planted in the same tree. Those
  results were contaminated and I discarded them.

## Scripts

- Added `agent_work/scripts/model-mutations.sh` (indexed). Changed `gate.sh` (the model
  coverage step) and `check-agent-work.sh` (the `## Model changes` rule).

## Knowledge

- Updated `agent_work/kb/control-model-properties.md` (disruptions, coverage, drift guard)
  and its index line; CODING-APPROACH.md sections 8.1 and 9.
- Updated `agent_work/kb/agent-property.md`: why a VM started while fenced gets one more
  watch tick before the self-fence oracle reports it.

## Questions

- none: the brief's step 6 asks for a mechanical guard in the code→model direction, and
  the analysis's item 6 for a review rule in the model→code direction. Both are built; the
  report flags the difference instead of choosing.
