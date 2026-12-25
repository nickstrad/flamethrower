# What becomes of the build review's deferred minors?

Owner: agent (part A), planner (part B). Status: open. Raised by Fable 5.2 (re-review of the
repair round), 2026-12-23.

**Question.** The repair round deferred 14 of the build review's minor findings and partly
fixed two. Until now they were listed only in
`/root/runs/flamethrower-2026-12-22/build-repair-report.md`, outside the repository. The
re-review accepted every deferral's reason and added three follow-ups of its own. Each line
below needs a unit of work or a planner ruling.

**Why it matters.** None blocks alone, but one is a test the plan names for slice 4, and one
got worse with the drain fix. A list that lives outside the repository is lost at the next
handoff.

## Part A: work for an agent, one unit each, in this order

1. ~~**Slice 4 cancel leg (plan-named, owed).**~~ Done 2026-12-23 (`opus/followups`,
   Nick's ruling): `TestCancelCrashAtResultWrite` in `internal/clustertest` kills the real
   `flamed` at both points; no defect found. Was: No harness kills `flamed` on both sides of the
   result write during a cancel against a late success. Add a leg armed at
   `decide.after_intent` and `decide.after_result`.
2. **The Complete retry can hold a drain past its deadline.** `internal/agent/node.go`
   retries Complete with `time.Sleep` and a background context for up to five minutes.
   Since `flame node drain` now ends the agent, `drain` waits on that loop after the
   deadline. Bound the loop by the drain and test it.
3. ~~**`gc --delete` checks its lock once.**~~ Done 2026-12-23 (`opus/followups`, Nick's
   ruling): `control.RunGC` checks before the first delete and every `GCCheckEvery` (16)
   deletes; `TestGCStopsWhenItsLockIsLostMidRun_I14`. Was: `cmd/flamed/main.go` checks the exclusive lock
   just before `RunGC` and not again. If the session ends during a long deletion, a
   `flamed` can start serving beside it. Check between batches, or watch as `serve` does.
4. ~~Heartbeat locks attempt then job.~~ Done 2026-12-25 (`completeness/n5-control`,
   ruling D29): Heartbeat locks the jobs of the attempts it names first, the deadlock
   retry is gone, and `TestHeartbeatQueuesBehindTheJobLock_D29` holds it. Was: Heartbeat
   locks attempt then job; every other path locks job then attempt
   (`pgstore/membership.go`). The deadlock is retried today.
5. ~~`FinishAttempt` accepts an unsettled `LOST`.~~ Done 2026-12-25
   (`completeness/n5-control`, ruling D30): a late failure leaves the attempt `LOST` and
   adds its detail to the reason; `TestLateFailureLeavesALostAttemptLost_D30`. Was:
   `FinishAttempt` accepts an unsettled `LOST`, an edge section 2.2 does not have. Charged
   once either way; the planner should say which state a late failure leaves.
6. ~~A 412 on an agent PUT is taken as done with no `HEAD`; `artifact_conflict` exists
   nowhere.~~ Done 2026-12-25 (chunk n5-agent, D32): `Uploads` signs a HEAD beside each
   PUT; a 412 is followed by it; a different size is `artifact_conflict`
   (`internal/agent/reasons_test.go`).
7. ~~The disk gate does not subtract drives already staged.~~ Done 2026-12-25 (chunk
   n5-agent): `Node.free` subtracts every held attempt's reservation; no claim while it
   is zero (`internal/agent/diskgate_test.go`).
8. ~~The session file is written only after Register succeeds.~~ Done 2026-12-25 (chunk
   n5-agent): written before Register with the candidates that may be live
   (`internal/agent/sessionfile_test.go`; the agent property's bound is now `tick`).
9. ~~`/v1/nodes`, the node rows of `/v1/status` and `GET /v1/gc` are unbounded.~~ Done
   2026-12-25 (`completeness/n5-control`, PLAN.md section 13.1): `/v1/nodes` pages like
   jobs; the other two stop at 500 and say `truncated`; `TestNodeListsAreBounded`,
   `TestGCReportIsBounded`.
10. ~~`cobra` is pinned at v1.0.0.~~ Done 2026-12-25 (chunk n5-agent): v1.10.2.
11. Empty join and API tokens only warn.
12. The I10 property draws six fixed fates; the plan names partial uploads, abandoned
    attempts and old agents alive.
13. `internal/agent/node.go` has tests for drain and self-fence only; there is no fuzz
    target for HTTP bodies, no model-store/Postgres contract suite, and the gate's `-race`
    step omits dependents.
14. `demo-s4`'s "kill during upload" is a crash point, not a SIGKILL
    (`agent_work/questions/2026-12-23-demo-s4-upload-kill.md`). The other half, grants
    read from `job_events`, was done in the 2026-12-23 strengthening pass.
15. CLI downloads still buffer the whole output in memory (bounded by the output cap).

## Part B: needs a plan change first (planner)

- ~~Every stage error that is not `blob_corrupt` is reported `stage_timeout`.~~ Done
  2026-12-25 (chunk n5-agent, D32): `stage_failed` / `collect_failed`.
- ~~A symlink or special file in `/work/out` classifies as `guest_crashed`.~~ Done
  2026-12-25 (chunk n5-agent, D32): the `invalid` flag, `output_invalid`.
- ~~A bad token gets 401 with `kind: "validation"`; section 2.5 has no auth kind.~~ Done
  2026-12-25 (`completeness/n5-control`, ruling D31): 401 with `kind: "auth"`,
  `code: "unauthorized"` on every route, for both tokens;
  `TestEveryRouteRefusesABadToken_D31`.
- `POST /v1/blobs/uploads` now also returns a signed GET for a stored digest, so that
  `flame preflight --remote` can read its probe back. The repair changed the route's row in
  PLAN.md section 2.5. The re-review accepted it: the route already needs the API token,
  and the URL is for one key and one method (S8). Say here if a separate route is wanted.

**What would settle it.** Part A: each line closed by a commit, then struck from this file.
Part B: a PLAN.md edit, or a line here saying the current behaviour stands.

## Progress notes

- 2026-12-23, Opus 5.5 (strengthening step 3): the agent now reads time only through an
  injected `Clock` (the Complete retry of item 2 sleeps on it instead of `time.Sleep`;
  its bound and background context are unchanged). `internal/agentprop` is a stateful
  property of the real agent against the real control plane (part of item 13). It holds
  item 2 and item 8 at today's bounds (drain may run one Complete backoff past its
  deadline; registration after a crash at the new crash point `agent.after_register`
  recovers within the session TTL) and names this file where it does, so tightening
  either is a one-line change to its bound.

## Rulings, 2026-12-25 (Fable 5.2, planner, on Nick's delegation)

PLAN.md section 13.1 settles this file. Part A: item 2 is the `fable/drain-deadline`
chain; 4 is D29; 5 is D30; 6 is D32; 7, 8, 9 and 10 are built as that section says (chunks
`n5-control` and `n5-agent`); 11 is D37 (chunk `n2-code`); 12, 13 and 15 are left out on
purpose as test depth; 14 is answered (the crash point stands). Part B: D32 (stage reasons,
the `invalid` flag), D31 (auth kind); the signed GET stands. This file moves to
`answered/` when chunks `n5-control`, `n5-agent` and `n2-code` have landed.
