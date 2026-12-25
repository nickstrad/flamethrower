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

## Disruptions, coverage and drift (Opus 5.5, strengthen, 2026-12-23)

Evidence: `internal/control/model_disrupt_int_test.go`, `model_coverage_int_test.go`,
`model_drift_test.go`, `agent_work/scripts/model-mutations.sh`.

- The disrupt action does not model partial effects. It draws a call and one fault (an
  operation that call reaches; fail or lose-reply; 1st-3rd matching call) or one crash
  point, lets the call's own action make the disturbed call first (`r.disrupt`), then
  makes the normal call as the retry, then one reaper tick at the same instant. Only then
  is the state compared with the model, which applied the call once, undisturbed. In
  between, `r.lenient` skips reply comparisons (`r.answerf`) and the model comparison,
  but `safety` still runs on the state right after the disturbed call. Keep new actions
  in that shape: draws first, `r.disrupt(closure)` right before the real call, then
  `r.checkFirst(got)`.
- Crashes in process: `env.crash` (a `crasher`) is the Service's CrashFunc; an armed
  point panics with `crashed`, `r.disrupt` recovers it and builds a new Service
  (`env.tryRestart`). Crash points sit between transactions, so the unwinding is a
  rollback at worst.
- A draw that cannot fire is decoration. The first version drew faults on operations
  no modelled call makes, and drew calls with nothing to act on (about 1 attempt per
  case: most claims are fenced or find nothing eligible). Then "fault did not fire" was
  most of the draws, and reverting review finding 1 survived 60 cases. `makeBusy`
  (submit + claim on an ACTIVE capable node) and `evict-busy` fixed that. The coverage
  verdict now fails a profile whose draws never fired.
- Coverage is a verdict. `TestModelControlPlane` must reach every job, attempt and node
  state the code declares, plus the events review named; `_Disruptions` must reach every
  drawn operation, both modes, a read fault in the loss path and every crash point. The
  old generator never produced a late success that wins or a dispatch-limit failure, even
  at 60 cases. The `late-success` and `dispatch-limit` scenario actions drive the real
  calls there. Coverage is probabilistic: keep each required event comfortably above
  zero at the default 30 cases, or the gate turns flaky.
- `TestModelDriftGuard` parses the source (go/parser): states, `x.crash("...")` literals,
  `objstore.Op` constants and `control.Store` methods. A new one must be added to the
  model's lists (and is then required by the coverage verdict). It found six Store
  methods that had never been accounted for, including `MarkStopRequested`, which nothing
  in `internal/control` calls.
- *A disruption that did not happen no longer relaxes the retry's reply check*
  (strengthening repair round, review minor 5). When the drawn crash point is not reached
  or the drawn fault does not fire, the first try was an ordinary call and the retry a
  plain duplicate, which must give the model's single-call answer (I8). The exception is
  `duplicateDiffers` in `model_disrupt_int_test.go`: a heartbeat repeated with the same
  seq is stale by design, so it stays lenient. Setting `lenient` only on a real disruption
  for every call failed the first run at a heartbeat retry ("accepted false; model
  true"). About 120-230 retries per default run are now compared strictly.
- *The drift scanner refuses what it cannot read* (review minor 4): an `x.crash(...)` whose
  argument is not a string literal, a `const X JobState = <not a literal>` and a
  `JobState(<not a literal>)` conversion fail the scan; `X = JobState("…")` is read.
  `TestDriftScannerRefusesWhatItCannotRead` plants each in a temp package.

## The 2026-12-25 rulings in the model (Fable 5.2, chunk n5-control, 2026-12-25)

Evidence: `internal/control/model_int_test.go`, `model_coverage_int_test.go`,
`model_disrupt_int_test.go`, `rulings_int_test.go`, `lockorder_int_test.go`, and their
runs on vm-1 (base 9a5ec0a against the branch).

- *D27.* `mNode.drainRequested` mirrors `nodes.drain_requested`; `compare` checks it. The
  mark lives only on a `LOST` node (the table has a CHECK), so the model clears it
  wherever the node leaves `LOST`: `doRegister` (the session starts `DRAINING` with a
  fresh deadline) and evict. The `drain-lost` action makes a node `LOST` first, so the
  region is reached by construction, not by luck.
- *D28.* `model.release` has three outcomes: lease live → `ABANDONED`; lease expired and
  the attempt still live → `LOST` `lease_expired` and the loss path (charge, outcome
  check) inside the same call; already settled → nothing. The `release-expired` action
  advances past the lease and draws whether the reaper ticks before the Release and
  whether the agent wrote a success outcome first. Write the outcome *after* the last
  `advance`: an advance asserts nothing changed, and a new object is a change.
- *D30.* `settleFailure` on an attempt that is already `LOST` appends the report to the
  reason (`<loss reason>; reported <reason>`), sets the exit code once, and charges
  through the loss path only if the attempt was not settled yet. It emits no event.
- *D29 and the lock strength.* The barrier in `TestHeartbeatQueuesBehindTheJobLock_D29`
  is a job row lock the test itself holds in a second connection; it waits until
  `pg_locks` shows the call under test queued, then lets go. That test, not the model,
  is what catches a lock-order regression: the model's calls are sequential. See
  `agent_work/pain-points/2026-12-25-fk-check-locks-out-of-order.md` for why node and job
  rows are locked `FOR NO KEY UPDATE`.
- `Drain` of an unknown node answers code `unknown_node`; the model's `errKind` returns
  the code when there is one, not the kind.
- Margins at the default 30 cases. With `release-expired` at weight 3 the thinnest new
  events were "release: after the reaper" (4 to 5 a run) and "release refused as
  expired, success outcome" (3 to 5): the scenario fires only when `makeBusy` finds an
  `ACTIVE` capable node, about 11 times in 30 cases. At 3 a run a required event is
  missed about one run in twenty, which would be a gate flake. Weight 6 and a success
  outcome in 3 draws of 5 gave 12 to 24 and 10 to 31 over three runs.

## After Astra's review of the rulings (Fable 5.2, chunk n5-control repair, 2026-12-25)

Evidence: `internal/control/review_findings_int_test.go`, `lockorder_int_test.go`,
`model_int_test.go`, and their runs on vm-1 before and after the repair
(`/root/runs/flamethrower-completeness-build-2026-12-25/n5-control-repair-evidence/`).

- *A drain outlives its session (D27 as amended).* The model's reaper sets
  `drainRequested` when the node it expires was `DRAINING`, and `doRegister` keeps
  `DRAINING` when it supersedes a `DRAINING` session; both start the session with a fresh
  deadline, which `doRegister` checks. The `drain-vanish` action drives both doors
  (weight 2) and the coverage list requires each.
- *`makeBusy` can no longer revive a draining node by taking its session over.* That
  was how scenarios got an `ACTIVE` node back. It now deregisters the draining session
  (the drain ends at `LEFT`) and registers again, twice at most: a node that returns to a
  kept drain starts `DRAINING` once more before it can start `ACTIVE`. Any new scenario
  that needs an `ACTIVE` node should go through `makeBusy`, not a bare supersede.
- *Count what the settling transaction found.* `Store.SettleFailure` returns a
  `Settlement` whose `EndedAs` is set by exactly one call per attempt, from the attempt
  row locked under its job. `Service.Complete` reads the attempt before it fetches the
  outcome, and the lease can run out in between; anything derived from that first read
  (state, settled) is stale by the time it matters. To hold a call at that point in a
  test, put an objstore barrier on the outcome key's GET and move the clock while it
  waits (`TestCompleteThatCrossesExpiryCountsALoss_D30`).
- *The store names its isolation level.* `pgstore.Store.tx` begins at READ COMMITTED. A
  test can give the store's connections another default by adding
  `default_transaction_isolation=repeatable%20read` to the URL (pgx passes unknown URL
  parameters to the server as session settings). Write the space as `%20`: Go's
  `url.Values.Encode` writes `+`, and Postgres then refuses the connection with
  `invalid value for parameter "default_transaction_isolation": "repeatable+read"`.
- *A reason is not a place to keep a flag.* An attempt's loss reason can be an agent's
  free text (`stopped:<reason>` from a heartbeat). The "already noted" marker for a late
  failure is the column `attempts.late_failure_noted` (migration 3), not a search of the
  reason.
- *The thinnest event of the disruption profile was `disrupt: crash
  complete.after_charge`.* Only a Complete of a failure outcome that charges reaches that
  point, and it was drawn one time in three among a Complete's crash points: 5 a run on
  c2e2b75, then 7, 2, 4 and 0 over four runs in the repair round, and the run with 0
  failed the gate's coverage verdict (14/15). `completePts` in `model_disrupt_int_test.go`
  now lists it three times in five; three runs after that gave 5, 8 and 5. The other
  crash points are reached 6 to 27 times a run. When a coverage line misses, look at the
  counts of the missed event in earlier logs before suspecting the change under test: a
  mean of 3 or 4 misses about one run in thirty by itself.
