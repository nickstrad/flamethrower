# n5-control (completeness chunk: rulings D27 to D31, bounded lists) — Fable 5.2 — 2026-12-25

Branch / commits: `completeness/n5-control`; 4e7b83f (product, tests, plan), 0867cf0
(demo-s4), and the commit that adds this file. Base: `main` at 9a5ec0a.

## What was done

- Built the control-plane half of PLAN.md section 13.1: D27 (a drain of a `LOST` node is
  remembered: migration 2, `nodes.drain_requested`, Register starts `DRAINING`, the reply
  and `flame node drain` say the state found and whether the drain is pending), D28
  (Release of an expired lease is a loss, in the same call), D29 (Heartbeat locks job
  then attempt; the deadlock retry is gone), D30 (a late failure leaves a `LOST` attempt
  `LOST`), D31 (error kind `auth`, 401 on every route for both tokens), and the bounds:
  `/v1/nodes` pages, `/v1/status` node rows and `GET /v1/gc` keys stop at 500 and say so.
- Tests first. The witnesses (`internal/control/rulings_int_test.go`,
  `latefailure_int_test.go`) were run on 9a5ec0a in a scratch worktree and failed there:
  D27, D28 release-first and its outcome check, D30 (both tests), D31. The reaper-first
  leg of D28 and the one-millisecond-before-expiry boundary pass on base, as they should.
- D29 has its own barrier test (`lockorder_int_test.go`): the test holds the job row
  lock, waits until `pg_locks` shows both calls queued, lets go, and neither may fail.
  It found a second cause of the old deadlock that the retry had hidden (see Pain points)
  and the fix is the `FOR NO KEY UPDATE` lock strength on node and job rows.
- Verified: `make test-int` green on the working tree; three more runs of
  `TestModelControlPlane` after the weight change; four mutations caught in a scratch
  worktree; `go test ./internal/cli/ ./internal/httpapi/` for the operator-facing text.
  The gate and the demos run on the final commit and their output is in the chunk report
  (`/root/runs/flamethrower-completeness-build-2026-12-25/n5-control-report.md`), not here.
- Decided where the brief left it open: evict drops the drain mark; Deregister never
  meets one (the table allows the mark only on a `LOST` node); a failed loss path inside
  Release is logged and left to the reaper, the reply is still success; the CLI's
  authentication failure exits 1 (the CLI has no exit-status scheme yet); `ErrAuth` wraps
  `ErrValidation`, so the agent's Complete retry loop, which this chunk may not edit,
  still gives up on a bad token instead of retrying for five minutes.

## Model changes

The model now encodes PLAN.md section 2.2 (the two edges the drawing does not have: an
expired Release is `LOST`, a late failure leaves `LOST`) and PLAN.md section 2.4 (Drain by
state, `drain_requested`, Register of a marked node, the Release lease condition), as
edited in 4e7b83f for rulings D27, D28 and D30.

- `internal/control/model_int_test.go`: `mNode.drainRequested`, compared with the row;
  `doDrain` by state (unknown node → `unknown_node`); `doRegister` spends a pending drain
  (`DRAINING`, fresh deadline); evict clears the mark; `model.release` with the lease
  condition and the loss path in the same call; `settleFailure` leaves `LOST` and appends
  the report. New actions `release-expired` (weight 6) and `drain-lost` (weight 2).
- `model_coverage_int_test.go`: seven new required events. `TestModelControlPlane` went
  from 31/31 on base to 38/38. The new regions the brief names: "register: a pending
  drain starts the node DRAINING" (39 to 53 a run) and "release: refused, the lease had
  expired (LOST)" (34 to 62), plus the drain of a `LOST` node remembered, evict of a
  marked node, release with the lease live, release refused with a success outcome (10
  to 31) and release after the reaper (12 to 24). Nothing was removed from the required
  list.
- `model_disrupt_int_test.go`: `release-expired` is a disrupted call on the loss path.
  `TestModelControlPlane_Disruptions` stays 15/15 (its required list is operations,
  modes and crash points; none was added by this chunk).
- `model_drift_test.go`: the two new Store methods (`ListNodesPage`, `StatusNodes`) are
  listed as reads the model does not call.
- `internal/agentprop`: the forced scenario `drain-lost` and its required event
  "drain: of a LOST node, agent came back"; 15/15 on base is 16/16 now.

## Pain points

- `agent_work/pain-points/2026-12-25-fk-check-locks-out-of-order.md` (new): a
  foreign-key check takes `KEY SHARE` locks outside the lock order; an hour.
- `agent_work/pain-points/2026-12-23-agent-property-gate-flake.md` (seen again, not
  edited: chunk n5-flake owns it): the first run of the agent property with the new
  scenario failed 15/16 on `stopped:collect_timeout` only; the next run was 16/16.
- `agent_work/scripts/model-mutations.sh` lost its logs when `MUTATION_LOGS` named a
  directory that did not exist; fixed in the script (it creates it), no file.

## Scripts

- `agent_work/scripts/model-mutations.sh`: four mutations added
  (`heartbeat-locks-attempt-first`, `node-lock-for-update`, `release-ignores-lease`,
  `drain-of-lost-forgotten`), `mkdir -p "$MUTATION_LOGS"`; index line and last-run note
  updated in `agent_work/scripts/README.md`.
- Reused: `agent_work/scripts/run-demos.sh`, `agent_work/scripts/gate.sh`,
  `agent_work/scripts/check-diagrams.py`, `agent_work/scripts/check-agent-work.sh`.
- `scripts/demo-s4.sh`: both drain legs print and check the reply.

## Knowledge

- `agent_work/kb/control-model-properties.md`: a section on how the rulings sit in the
  model, where D29 is tested, and the coverage margins.
- `agent_work/kb/agent-property.md`: the drain gotcha rewritten for D27 and the new
  scenario.
- `agent_work/kb/README.md`: index hook.
- `docs/knowledge/operating-flamethrower.md`: what `flame node drain` answers by state,
  the expired Release, the late failure, the list bounds, the auth kind.
- `docs/knowledge/demo-oracles.md`: line citations of `demo-s4.sh` moved with the script.
- `docs/ux-work-guide.md`, `README.md`, `CODING-APPROACH.md` (six error kinds; no
  deadlock retry; `FOR NO KEY UPDATE`), PLAN.md sections 2.2, 2.4, 2.5, 3.2.

## Questions

- `agent_work/questions/answered/2026-12-25-draining-node-that-vanishes.md` (planner, new;
  answered and moved in the repair round): a node drained while `ACTIVE` that then goes
  `LOST` returned `ACTIVE`.
- `agent_work/questions/2026-12-23-deferred-review-minors.md`: items 4, 5 and 9 of part A
  and the auth line of part B struck; the file stays until `n5-agent` and `n2-code` land.

## Diagrams

none — no process, store, route between containers, trust boundary or package
responsibility moved. The routes are the same set (`docs/diagram/containers.md` lists
them; `GET /v1/nodes`, `/v1/status`, `/v1/gc` and `drain` changed their bodies, not their
ends), the new column is in a table the diagrams draw as one store, and
`agent_work/scripts/check-diagrams.py` prints `check-diagrams: OK (6 diagrams)`.
