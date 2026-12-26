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

**Scenarios wait for the fact they claim (chunk n5-flake, Fable 5.2, 2026-12-25).** A
scenario action returns only when its region was reached, and fails the case if it was
not. Evidence: `agent_int_test.go` (`await`, `queueBound`, `prepVM`, `fenceScenario`,
`budgetScenario`), the witness `collect_timeout_int_test.go`, and the runs under
`/root/runs/flamethrower-completeness-build-2026-12-25/n5-flake-evidence/`.

- *A stop report is not at flamed when the agent queues it.* When the collect budget ends
  an upload the agent puts `collect_timeout` in its `stopped` map; it reaches flamed in
  the next heartbeat, up to 2 s of clock time later (PLAN.md section 2.4). If the session
  ends first (evict, takeover, kill -9, a crash while registering) the report is never
  sent and flamed records the attempt as `evicted`, `superseded` or `session_expired`.
  The attempt is `LOST` and settled the same way under any of these reasons; only the
  label differs. The collect-timeout scenario used to return when the hold ended, so
  whether a run recorded `stopped:collect_timeout` depended on what its two evict-group
  cases drew next: the gate's 14/15 flake, about one run in three. It now advances until
  the attempt whose upload was held (`hangRec.url` names it) has that reason, bounded by
  one heartbeat; the stage-timeout scenario waits for `stage_timeout` the same way.
- *A scenario's job waits its turn.* Claim grants in submission order
  (`PendingCandidates`: `ORDER BY accepted_at, job_id`) and the node has two slots. A hang
  job runs to its 25 s run timeout and is charged and rerun until three attempts are
  charged, so two hang jobs ahead can keep a new job waiting more than a minute. The
  scenarios waited a fixed 90 s from their submit and failed when the queue was deeper
  (seed 13808450454844790303: the fresh-image job was granted 84.75 s after its submit and
  its held fetch was 5.5 s old at the deadline). They now wait `queueBound()`: 30 s plus,
  for every job not yet terminal, its uncharged attempts times (stage budget + run
  timeout + collect budget). It is a deadline for a stuck harness, not an oracle. The
  oracle starts when the hold is taken: it must end within the budget, by the budget.
  The repair phase's bound is the larger of four minutes and `queueBound()`.
- *`prepVM(why, need)` holds a VM that outlasts what the scenario's oracle observes*
  (repair round after Astra's review, Fable 5.2, 2026-12-25). Each VM record has `endsBy`,
  when its scripted guest would end by itself (`runWrap` gives every VM its own
  `vmmtest.Runner` so the script can write it). A VM already running is accepted only if
  it has `need` left; otherwise `prepVM` submits a hang job and waits for such a VM. It
  returns the VM. **`need` is the last moment the scenario's oracle looks at the VM, plus
  a margin, never the moment its region is counted.** A guest that ends by itself between
  the two lets the region count while the oracle has nothing to report. That happened:
  the fence scenario asked for SelfFence + 2 ticks, the step past SelfFence counted the
  region, `checkSelfFence` needs the VM late at two steps in a row (the second up to
  SelfFence + 4 ticks after the last accepted heartbeat), and a reused guest with 8.5 s
  left passed the scenario with the watch disabled (`a2-selffence`). The needs now, each
  a named constant beside the timing constants:
  - fence: `fenceLook + tick` (9.75 s): the guest outlasts the whole
    stall, and the scenario fails the case unless that VM was killed after SelfFence and
    before its guest's own end;
  - drain: `drainBound + 2*tick`. Run may take `drainBound` (15.9 s) to return, so an
    agent that hears of the drain and ignores flamed's deadline is on time whenever the
    guest ends inside the bound (the old need, drain grace + two heartbeats = 9 s, left
    9 s to 15.9 s open). The mutation `drain-deadline-ignored` is that agent;
  - evict, supersede: `fencedNeed` (two heartbeats, 4 s), and the need alone is not what
    makes these two bite; see the next item.
  The witness is `prepvm_edge_int_test.go` (`TestScenarioGuestOutlastsTheOracle`): one
  guest with a chosen time left on each side of each boundary, then the scenario, then
  what `prepVM` did. The gate runs it on healthy code; with a mutation planted every
  fence (or drain) case must fail: `model-mutations.sh --run
  '^TestScenarioGuestOutlastsTheOracle$/^fence$' a2-selffence`, and `/^drain$'
  drain-deadline-ignored`. (The first brief asked for "always start its own hang job".
  Reuse is kept because one more 75 s hang job per scenario deepens the queue the other
  scenarios wait behind; with the longer needs a hang job's VM is reusable for the fence
  scenario in its first 15 s and for a drain in its first 8.6 s.)
  When you add a scenario that takes a `need`, or change a scenario's bound, derive the
  need from the bound's constant and add its two boundary cases to the witness.
- *Evict and supersede look at the VM they chose one heartbeat after its session ended*
  (second repair, Fable 5.2, 2026-12-26, after Astra's confirm review, finding 1, and the
  arbiter's ruling). **Corrected here: the first repair's entry said these two oracles
  "see the VM once, at the heartbeat that fences the agent". They did not.** `evict`
  waited for a new session and `supersede` for `Run` to return, each for up to
  `hbEvery + 2*maxBackoff + 4 ticks` (15.8 s), and only then asked whether the VM still
  ran. In 15.8 s a guest with 4 s left has ended by itself, and any guest has been
  killed by the self-fence watch (8 s after the last accepted heartbeat). So an agent
  whose fencing path kills nothing and waits for its guests passed both scenarios
  whatever the guest, and one that answers the fencing 3.5 s late without killing or
  waiting passed them on the 4 s guest (Astra's probes `observe.diff` and
  `delayed.diff`, under `/root/runs/flamethrower-completeness-build-2026-12-25/n5-flake-confirm-evidence/`).
  The kill's cause cannot tell these apart: the fencing path (`onFenced`, and `Run`'s
  exit after a fence) and the self-fence watch both kill with `vmm.KilledSelfFence`
  (`internal/agent/node.go`). Time can. The scenarios now hand the VM `prepVM` chose to
  the action (`evictVM`, `supersedeVM`), and `fencingWatch` looks at it `fencedLook`
  (one heartbeat and two steps, 2.5 s) after the session was ended, first waiting in real
  time without moving the clock. The case fails unless the VM is dead then. At that
  moment its guest has at least 1.5 s left (`fencedNeed`) and the watch is not due
  (`watchFencing` fails the case if the last accepted heartbeat is too old for that to
  hold, or the VM is not running when the session ends), so only the fencing heartbeat
  can have killed it. The scenario counts `evict: the chosen VM was killed by the
  fencing heartbeat` (and the same for supersede); it is not on the coverage list,
  because a case that lacks it has failed. The witness's evict and supersede cases
  require that count, with guests of 3.75 s, 4 s and 20 s, and on the first repair's
  code (`b68bb10`) they fail for the lack of it. Both probes are mutations:
  `model-mutations.sh --run '^TestScenarioGuestOutlastsTheOracle$/^(evict|supersede)$'
  fenced-no-kill fenced-late-no-kill`; every evict and supersede case must fail under
  each. Limits: only the scenario's chosen VM is looked at this way; the VMs the random
  `evict` and `supersede` actions meet get the old check (dead once the agent has a new
  session, or `Run` returned). And a fencing path that kills late but inside 2.5 s is
  not told from one that kills at once.
- *One group can run alone.* `-run '^TestAgentAgainstControlPlane$/^drain$'` passes or
  fails on the property; the coverage verdict prints `not judged (1 of 3 groups ran)`,
  which the gate does not read as coverage. `make test-seeds` replays the pinned seed
  this way. `agent_work/scripts/agentprop-repeat.sh` runs the property N independent
  times under the gate lock and counts.
- *A coverage miss has no seed.* rapid prints a seed only when the property fails; the
  cases of a run that passed and missed a region cannot be replayed
  (`agent_work/pain-points/2026-12-25-coverage-miss-has-no-seed.md`). Force the order
  instead: `go test -overlay` with a copy of the test in which the scenario is followed
  at once by the suspect action (the forcing files are kept with the evidence above).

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
- *Bounds hold today's design, including one deferred minor.* The drain bound allows
  one Complete backoff past the deadline (a4, the `fable/drain-deadline` chain).
  Registration after a crash at `agent.after_register` was allowed the session TTL (a6)
  until chunk n5-agent wrote the session file before Register (PLAN.md 13.1); both
  register crash points now have the bound `tick` (`crashRegisterAt`). Green at that
  change: `MODEL COVERAGE TestAgentAgainstControlPlane: 15/15`, about 100 s.
- *Reasons since D32 (chunk n5-agent).* A `failGet` fault consumed by a staging fetch now
  ends the attempt `stage_failed`, not `stage_timeout`; only the `hangGet` hold reaches
  `stage_timeout`, and only `hangPut` reaches `stopped:collect_timeout` (the coverage list
  is unchanged and still requires both). `losePut` (the write landed, the reply was lost)
  now exercises the agent's HEAD after the retried PUT's 412 through the in-memory
  store's signed HEAD; same size, so it is still done.
- *Cost.* (Measured again 2026-12-25 with the waiting scenarios: 45 to 100 s, mean 67 s,
  for the default six cases on a busy vm-1.) About 6 to 15 s of real time per case (the scenario actions plus 14 random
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
- *Superseded 2026-12-25 (see "Scenarios wait for the fact they claim"): the fence scenario
  did not reach the region in every case, only in every run so far*
  (Fable's confirm review, 2026-12-23). `prepVM` accepts any VM already running, so when
  an earlier random job's short VM is alive it submits no hang job, and that VM can end
  before SelfFence (read from the code, not traced). The green run at 3ba1607 counted the region in 4
  crossing steps over 6 cases. A run is still red whenever a2 is reverted: any case that
  reaches the region fails the oracle (4 of 4 independently seeded runs), and a run in
  which no case reached it fails the coverage verdict. Making `prepVM` always start its
  own hang job would make it per case.
- *`--repeat` evidence before the confirm review was one draw counted K times*:
  `agent_work/pain-points/2026-12-23-mutation-repeat-replays-failfile.md`.
