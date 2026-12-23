# The agent's stateful property (`internal/agentprop`)

Added by Opus 5.5 (strengthening step 3), 2026-12-23. Evidence: the files named below and
their runs on vm-1 (`make test-int` env, `go test ./internal/agentprop/ -rapid.checks=N`).

**What it is.** `TestAgentAgainstControlPlane` runs the real `agent.Node` against the real
`control.Service` through the real `httpapi` server and client (httptest), on real
Postgres (`pgstoretest`, one schema per case) and the in-memory bucket behind
`objstore.Faulty`, with the scripted runner (`vmmtest.Runner`). One manual clock
(`internal/agent/agenttest.Clock`) is the control plane's `Clock` and, through one
`Scope` per agent instance, the agent's `Config.Clock`, the cache's and the runner's.
Actions are drawn with `rapid.T.Repeat`; the oracles are listed in the test's story
header. The package holds only a `doc.go` and the test, so the test may import adapters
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
- *Call deadlines stay on the wall clock.* `CallTimeout`/`ClaimTimeout` use
  `context.WithTimeout`. A "hang" stall parks calls until the stall is lifted (then they
  fail), which takes well under the 10 s call timeout in real time.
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
- *Bounds hold today's design, including two deferred minors.* The drain bound allows
  one Complete backoff past the deadline (a4) and registration after a crash at
  `agent.after_register` is allowed the session TTL (a6); both point at
  `agent_work/questions/2026-12-23-deferred-review-minors.md`. Tighten them when those
  are fixed.
- *Cost.* About 4 to 8 s of real time per case (14 actions, `maxActions`; rapid's Repeat
  draws about 30 steps and the rest are no-ops). Default 6 cases (`caseBudget`), about
  25 to 45 s; `-rapid.checks=N` runs all N (40 took 4 m 45 s on vm-1). Set `FLAME_AGENTPROP_LOG=1` to see the agent's
  and flamed's logs on stderr.
- *At the default budget the self-fence oracle bites about half the time* (Fable's
  review, 2026-12-23, bb4f9b1). With a2 reverted (`selfFenceWatch` never kills) the
  property failed at seed 3794402890476853612 and in 2 of 4 unseeded runs, and passed the
  other 2. Only a hang stall held past `SelfFence` while a VM runs reaches the oracle, and
  the passing runs counted `stall:past-self-fence` twice against four times in the
  failing ones. The statistics are printed but are not a verdict, so a gate run cannot
  tell which kind it was. Until the property has a coverage verdict, do not read one green
  run as evidence about self-fencing; `drain (finding 3)` was caught on the first run.
- *Stage and collect budgets are still wall-clock* (`context.WithTimeout` at
  `internal/agent/node.go` in `runGrant`), so no case can reach `stage_timeout` or
  `collect_timeout`; `check-imports.sh` does not look at `context.WithTimeout`.
