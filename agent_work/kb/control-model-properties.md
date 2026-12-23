# The control-plane model property and the membership families

Added by Opus 5.5 (helper, model properties), 2026-12-23. Evidence: the files named below
and their runs on vm-1 (`go test ./internal/control/ -run ... -rapid.checks=N`).

- `internal/control/model_int_test.go`, `TestModelControlPlane`: one rapid case = one
  schema + one in-memory bucket, `rapid.T.Repeat` run twice (about 60 steps). After every
  step it reads the whole real state (jobs, attempts, nodes, result.json bytes, every key
  under `jobs/`), checks the safety invariants on it alone (`safety`) and compares it to
  the model (`compare`). Actions that must change nothing (fenced, old seq, unknown
  attempt, replays) call `done(true)`, which deep-compares before and after. Run with `-v`
  to see `what the cases reached`; 30 cases take about 30 s, 400 about 7 minutes.
- The model mirrors the code's transaction boundaries, not just the plan: e.g. Release
  re-checks `dispatched >= max_dispatches` even for an already ABANDONED attempt, the
  heartbeat's stop list is computed even for a beat that is not accepted, and executions
  are counted by `MarkStarted`, by a failure outcome (even on a settled attempt) and by a
  winning success, but not by a success that loses. If the code changes one of these, the
  model must change in the same commit.
- `caseBudget` (env_int_test.go) replaced `capped`: it caps cases only when
  `-rapid.checks` was not given, and once a case fails every later case runs, so rapid's
  shrinking can reproduce it (`capped` made shrink runs pass trivially: "flaky test").
- `e.peer(t, ctx, at)` (membership_family_int_test.go) is a second Service over the same
  schema and bucket with its own clock and its own `objstore.Faulty`. Use it when two
  concurrent calls must see different `now` values (renewal at lease-1 ms against expiry
  at lease) or when a barrier must hold one caller's object-store call but not another's.
- `FOR UPDATE SKIP LOCKED` in `ExpireLeases` and `ExpiredNodes` means a reaper tick may
  pass over a row another transaction holds (Decide locks every attempt of the job to
  set `stop_requested`). The sweep then leaves it to the next tick; it never renews it.
  The cancel family models that as the reaper's `alt` and checks the next tick expires
  it. `PendingCandidates` no longer skips locked rows (see the commit fixing it): there a
  skip let a claim on another node pass over an older job still PENDING, which no
  sequential order explains (D23).
- Calls made of several transactions are modelled as several `call`s whose `apply`
  refuses to run out of order (`rPhase`), so `explain` only tries orders the code can
  produce: the reaper's loss path is expire → charge → decide.
