# Control-plane integration tests and concurrent families

Added by Opus 5.5 (helper, control properties), 2026-12-23. Evidence: the files named
below and their runs on vm-1.

- Fixtures live in `internal/control/env_int_test.go` (package `control_test`):
  `newEnv` builds the real `control.Service` on real Postgres (a fresh schema per call via
  `internal/pgstore/pgstoretest`) and a real object store behind `objstore.Faulty`, with a
  `fakeClock`. `eachBackend` runs a test on the in-memory store and, when
  `FLAME_TEST_S3_ENDPOINT` is set, on SeaweedFS (fresh prefix, deleted after). The fake
  agent writes `output.tar` then `outcome.json` the way `internal/agent/node.go` does.
- A fresh schema per rapid case is cheap: about 0.2-0.3 s per case including the goose
  migration, so the in-memory families cap at 40 cases and SeaweedFS at 10 (about 0.5 s a
  case there) unless `-rapid.checks=N` is given, which now runs all N (`caseBudget`,
  2026-12-23; the earlier `capped` applied the cap even then).
- `pgstoretest` must stay a `*test` package under `internal/pgstore`: a helper under
  `internal/control/...` that imports pgstore breaks `check-imports.sh`.
- `explain` is the sequential-order checker: groups run in order, calls inside a group
  permute, a call with an infrastructure error may or may not have landed, and `alt` gives
  a call a second way it may have gone.
- Model gotcha: `Complete` of a failure outcome is two transactions (`SettleFailure`
  charges, then `Decide` proposes failure, then a `GetJob` read for the answer); the
  reaper's loss path is the same shape. Another call's decision can land between them, so
  a model with atomic calls rejects legal histories (charged count says the failure Complete
  ran first, its answer says cancel won). The decide family models that split explicitly
  (`failureLostRace`, `mustEnd`, `pendingFailure`).
- A lost reply on a result write does not tell you whose decision was being published:
  the caller may have been re-publishing another call's stored decision.
- Do not call `rt.Fatalf` from a goroutine: rapid's failure is a panic. Collect results,
  classify after `wg.Wait`.
