# Stateful model properties for slices 3–5 — Opus 5.5 (helper; integrated by the build seat) — 2026-12-23

Branch / commits: `helper/model-props` (de26f8a, 88055b2, 38b29f4, 27a120d, e322801,
6dbdc10, 9137c3c, fe832ea) merged into `opus/build`. The helper wrote no work log by
instruction; the integrating seat writes this one from its report.

## What was done

- `TestModelControlPlane`: a rapid state machine over the real Service + Postgres with an
  injected clock (claims, renew, complete incl. late, cancel, drain/release, evict,
  restart, mixed arches, nodes without the firecracker capability, reaper ticks), checking
  I1–I4, I6–I8, I11–I13 after every action against a model; an hour jump at the end must
  leave nothing FINALIZING, live or LOST-unsettled.
- Six concurrent families (renewal vs expiry, final expiry vs late success, overlapping
  claims, drain vs claim, cancel vs late success/expiry/renewal with faults + restart,
  duplicate/reordered Register), each checked by "some sequential order explains it";
  families 2 and 5 also on SeaweedFS. `TestLivenessAfterFaults` (I5).
- Three bugs found and fixed: a losing late success on a LOST attempt was never settled
  (reaper re-read it every tick); two first Registers raced to a unique violation; a claim
  skipped jobs SKIP-LOCKED by a concurrent claim, breaking oldest-first (D23) —
  PendingCandidates no longer uses SKIP LOCKED (claims lock in queue order).
- Mutations caught: lease-expiry guard dropped in RenewLease; Claim's head-of-line `break`
  → `continue`; reaper expiring an hour late.
- Merge: conflict in `settleLost` resolved by keeping the telemetry `countWin` inside the
  helper's winner check; `make sqlc` regenerated with no further diff; `make test-int`
  and the demos re-run after the merge (results in build-progress.md).

## Pain points

`agent_work/pain-points/2026-12-23-rapid-repeat-coverage-blind.md` (helper, new): a case
cap that ignored `-rapid.checks` broke shrinking ("flaky test").

## Scripts

none — tests only; no command sequence worth keeping beyond `make test-int`.

## Knowledge

`agent_work/kb/control-model-properties.md` (new); `agent_work/kb/control-integration-families.md`
(case-count line corrected).

## Questions

`agent_work/questions/2026-12-23-release-after-lease-expiry.md` (planner): should Release
of an already-expired lease count as ABANDONED (uncharged) or LOST?
