# The agent's stateful property (`internal/agentprop`)

Added by Opus 5.5 (strengthening step 3), 2026-12-23. Evidence: the files named below and
their runs on vm-1 (`make test-int` env, `go test ./internal/agentprop/ -rapid.checks=N`).

**What it is.** `TestAgentAgainstControlPlane` runs the real `agent.Node` against the real
`control.Service` through the real `httpapi` server and client (httptest), on real
Postgres (`pgstoretest`, one schema per case) and the in-memory bucket behind
`objstore.Faulty`, with the scripted runner (`vmmtest.Runner`). One manual clock
(`internal/agent/agenttest.Clock`) is the control plane's `Clock` and, through one
`Scope` per agent instance, the agent's `Config.Clock`, the cache's and the runner's.
The oracles are listed in the test's story header.

**Shape (repair round, 2026-12-23).** The test runs three subtests (`drain`, `evict`,
`supersede`), two cases each by default. Each case runs its group's *scenario actions*
(`groups` in `agent_int_test.go`) in a drawn order, each after up to two random actions,
then `rapid.T.Repeat` over the random actions up to `maxActions`, then the repair phase.
A scenario action does whatever it takes to reach one region (`prepVM` holds a running
hang-job VM first) and does not count against `maxActions`. The fence scenario is in every
group. After the subtests, `agentCoverageVerdict` (`coverage_test.go`) prints
`MODEL COVERAGE TestAgentAgainstControlPlane: N/M` and fails the test on a miss; the gate
reads the line. The crash points it requires are read from `internal/agent`'s source, so
a new crash point is a coverage requirement at once (and one not written as a string
literal fails the scan). The package holds only a `doc.go` and the test, so the test may import adapters
that `internal/agent` must not (check-imports checks non-test imports only).

**Gotchas.**

- *It is not a simulator.* Goroutines are real. `advance` moves the clock one 250 ms
  step (the self-fence watch period), runs the reaper each clock second, then `settle`s:
  polls in real time until no call, transfer or VM is working (counted by the wrappers;
  a call parked by a stall and a guest waiting for its run time count as idle) and the
  activity counter has not moved for 8 ms, bounded at 3 s. Oracles that can be early on
  a slow host first wait again in real time *without moving the clock* (`eventually`),
  so lateness in real time never reads as lateness in clock time.
- *A VM can start while the agent is self-fenced.* The claim loop does not check the
  fence, so a grant that lands while fenced starts a VM that the watch kills at its next
  tick. Waiting in real time does not move the clock, so that tick never comes inside
  `eventually`: `checkSelfFence` reports a VM only if it was past the bound at two
  consecutive clock steps (`lateBefore`). Before this, the property failed about one run
  in three after a restart followed by a stall (gate at 112c7cd). The a2 mutation (the
  watch never kills) is still caught at seed 3794402890476853612.
- *An in-process crash must free the state-directory flock.* `flock` conflicts between
  two open file descriptions even inside one process, so a new `Node` on the same state
  directory cannot start until the dead one's `Run` has returned. `instance.die` makes the
  dead instance's calls, transfers and new VMs fail without reaching anything, kills its
  VMs, kills its clock `Scope` (armed timers fire at once, tickers stop) so backoff
  sleeps do not wait for the shared clock, and cancels `Run`'s context. At a crash point
  the goroutine also ends with `runtime.Goexit`, so nothing after the point runs (the
  session file is not written after `agent.after_register`). `Run` sends the heartbeat
  loop's result from a deferred call so a Goexit in that goroutine (a crash during the
  re-register after an `expired` fence) does not hang `Run`.
- *Call deadlines stay on the wall clock; budgets do not.* `CallTimeout`/`ClaimTimeout`
  use `context.WithTimeout`. A "hang" stall parks calls until the stall is lifted (then
  they fail), which takes well under the 10 s call timeout in real time. The stage and
  collect budgets run on the node's `Clock` (`budgetContext` in `internal/agent/clock.go`);
  `check-imports.sh` fails on any other `context.WithTimeout`/`WithDeadline` there. The
  test shortens both budgets to 10 s (flamed's `Limits`), and the `hangGet`/`hangPut`
  transfer faults hold a staging fetch (on a fresh image tag, since a cached blob is never
  fetched again) or the collect's `outcome.json` upload until its context ends;
  `checkBudgets` fails a hold that outlives its budget by two steps. Live-log segment
  uploads are never held: they run under a call deadline, not the collect budget.
- *flamed records a collect timeout as `stopped:collect_timeout`* (it is a stop report;
  `pgstore` prefixes the reason), and a stage timeout as `stage_timeout` (an outcome).
- *Seeds reproduce draws, not interleavings.* Which goroutine consumes an injected
  fault, or whether a heartbeat lands before a step, depends on real timing. Failing
  seeds have reproduced in practice, but a different failure can come back under the
  same seed (it did once: an injected `CreateIfAbsent` fault was consumed by `Submit`).
  The failfile under `internal/agentprop/testdata/rapid/` is written on every failure;
  delete it unless it is meant to be kept as a regression seed.
- *Drain of a node that is not ACTIVE answers success and does nothing*
  (`pgstore.Store.Drain`). After a stall past the session TTL the node is `LOST` until the
  agent re-registers, so a drain then is silently dropped and the agent comes back
  `ACTIVE`. The harness waits for a heartbeat accepted after the stall ended
  (`healthySince`) before draining. Filed as
  `agent_work/questions/2026-12-23-drain-of-lost-node.md`.
- *Bounds hold today's design, including one deferred minor.* Registration after a crash
  at `agent.after_register` is allowed the session TTL (a6); it points at
  `agent_work/questions/2026-12-23-deferred-review-minors.md`. Tighten it when that is
  fixed. The drain bound no longer allows a Complete backoff past the deadline (a4, fixed
  2026-12-25): the deadline abandons the retry. The property rarely has a Complete
  unanswered at a drain deadline, so it is not the witness of that fix;
  `internal/agent/complete_abandon_test.go` is (a unit property on the manual clock that
  drives the real `runGrant` through a failed stage, so it needs no VM and no Postgres).
  The evict and supersede bounds still carry `2*maxBackoff`: an `expired` fence waits for
  the attempts before registering again and nothing abandons Complete there.
- *Cost.* About 6 to 15 s of real time per case (the scenario actions plus 14 random
  actions, `maxActions`; rapid's Repeat draws about 30 steps and the rest are no-ops).
  Default 2 cases per subtest (`caseBudget`), about 55 to 70 s in all; `-rapid.checks=N`
  runs N per subtest. Set `FLAME_AGENTPROP_LOG=1` to see the agent's
  and flamed's logs on stderr.
- *The self-fence oracle bit about half the time before the repair round* (Fable's review,
  bb4f9b1: a2 reverted passed 2 of 5 default runs; the statistics were printed but not a
  verdict). Now the fence scenario carries a running VM through a hang stall past
  SelfFence in every case, and the coverage verdict requires that region
  (`self-fence: a running VM crossed SelfFence`). With a2 reverted the property failed 3
  runs out of 3 (`model-mutations.sh --repeat 3 a2-selffence`), and so did the drain
  revert, the stage and collect budgets put back on the wall clock, and the watch reading
  the wall clock (which fences forever and fails a crash scenario's liveness bound, not the
  self-fence oracle).
- *The fence scenario does not reach the region in every case, only in every run so far*
  (Fable's confirm review, 2026-12-23). `prepVM` accepts any VM already running, so when
  an earlier random job's short VM is alive it submits no hang job, and that VM can end
  before SelfFence (read from the code, not traced). The green run at 3ba1607 counted the region in 4
  crossing steps over 6 cases. A run is still red whenever a2 is reverted: any case that
  reaches the region fails the oracle (4 of 4 independently seeded runs), and a run in
  which no case reached it fails the coverage verdict. Making `prepVM` always start its
  own hang job would make it per case.
- *A unit test on the manual clock must wait for the heartbeat's first sleep before it
  moves the clock* (Fable, 2026-12-25, `internal/agent/complete_abandon_test.go`).
  `Node.register` calls flamed, then writes the session file with an fsync, and only then
  does `Run` start the heartbeat loop. A test that treats "Register was called" as
  "the agent is up" can advance the clock before the loop has armed its first timer; the
  clock then stops and the beat the test waits for never comes (seen once in about 100
  cases as `superseded: Run had not returned one heartbeat after the fence`, rapid seed
  9076208025983988943, not reproducible by seed). The test's clock wrapper notes the
  sleeps the node arms and the test waits until the heartbeat's first one is there.
  The same wrapper learns the drain deadline: it notes when a timer of the drain's length
  is armed, under the lock its `Advance` takes.
- *"The fake answered" is not "the agent acted on the answer"; wait for the loop's next
  sleep, and never for quiet* (Fable, 2026-12-25, repair after Astra's review, finding 2).
  The first version of that test waited in real time for the clock to see no activity
  for 3 ms and took the fake's `stopSent` flag as its signal. A heartbeat reply delayed
  60 ms after the flag was set made it spend its clock budget before the agent had the
  reply, and it failed on correct code. The driver now blocks on events (`events.await`:
  a channel closed on every timer armed, every call to the fake and Run's return) and
  one clock step is done only when each loop the step woke has armed its next sleep: the
  heartbeat loop arms it after `beat` has acted on the reply, the Complete retry after
  the failed call. The clock wrapper knows the two loops by their timer lengths (the
  heartbeat interval; `backoffDelay(0..5)`). The fake can also hold a reply that carries
  news until the driver has seen it chosen (`slow-reply`), which makes the delayed reply
  a drawn case with no sleep in it. Real time is only a watchdog. Set `CallTimeout` long
  in such a test: it is the node's one wall-clock deadline. The agent property
  (`internal/agentprop`) still waits for quiet in real time; that is its own design and
  was not changed here.
- *`--repeat` evidence before the confirm review was one draw counted K times*:
  `agent_work/pain-points/2026-12-23-mutation-repeat-replays-failfile.md`.
