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
- *How thin a margin is, and how to measure it* (chunk disrupt-coverage, Opus 5.5,
  2026-12-26). Every model run prints `MODEL MARGINS <test>: <n> <event>; ...`, each
  required event's count, thinnest first (`marginLine`, `model_coverage_int_test.go`).
  `agent_work/scripts/model-margins.sh 40 DIR` runs both properties 40 times with their
  own seeds under the gate lock (`MARGINS_PAR=4` runs four per hold, about 4 minutes);
  `model-margins.py` tabulates reach, min, median, mean and a miss estimate, the larger
  of a Poisson and a negative-binomial zero (counts are overdispersed, so the Poisson
  alone is optimistic). Read the minimum and the estimate together: a mean of 5 with a
  minimum of 1 in 40 runs is a gate that goes red about once in 170 runs.
- *Numbers, 40 runs each.* On main at 1217810 the disruption profile had two thin
  events: `crash complete.after_charge` (mean 4.6, min 1, about 1 in 55) and `fault
  GetStream` (mean 5.1, min 1, about 1 in 170; Astra's gate on `n1` missed it). The base
  profile had none (thinnest: the late success, mean 13.7, min 4). After af40254: no thin
  event; GetStream mean 18 (min 8), after_charge mean 31 (min 19), the thinnest is
  `crash loss.before_charge` (mean 8.2, min 3, about 1 in 3,600, unchanged by the fix;
  298 of its 380 hits come from evict-busy), and the base profile's late success has mean
  18.4. Tables: `/root/runs/flamethrower-completeness-build-2026-12-25/disrupt-coverage-evidence/`.
- *Why they were thin: `makeBusy` rarely got its own job granted.* Its scenario claim
  granted the new job 42 times in 241 (base, run 1 of the measurement on main) and 52 in
  305 (disruptions, Astra's red gate on `n1`): leases pile up on the one capable node (the disruption profile's clock hardly
  moves), the head of the D23 line is often too big for the room left, and every
  ungranted scenario job stays PENDING ahead of the next. complete-busy, the call that
  reads a success's output.tar and charges a failure, made its call 6 times in that
  run (83 in the first run after the fix).
  Now `makeBusy` takes the node over first when the model says only an empty node would
  serve the caller, and the disruption callers (`claim-busy`, `complete-busy`,
  `evict-busy`) take any fresh grant. `drawOutcome` writes a success before a call whose
  pending fault is on GetStream (verifyOutput reads output.tar only for a success) and a
  failure before a `complete.after_charge` crash (only a charged failure reaches it). If
  `loss.before_charge` ever needs headroom, the same lever applies: a success that wins
  returns before that point.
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
