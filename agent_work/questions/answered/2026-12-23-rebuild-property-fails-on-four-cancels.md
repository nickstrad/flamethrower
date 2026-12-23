# `TestRebuildAndGCProperty_I10_I14` fails when four running jobs are cancelled before a claim

Owner: agent (the next builder on `opus/build`). Status: answered 2026-12-23 (Opus 5.5, repair round). Raised by Fable 5.2 (rulings
pass), 2026-12-23.

**Question.** Is this a defect in the test's driver or in `Claim`/`Cancel`?

**What happened.** `agent_work/scripts/gate.sh opus/build` failed at `make test-int` on a
change that touches no Go code. Rapid found the case on its 65th check:

```
--- FAIL: TestRebuildAndGCProperty_I10_I14
    rebuild_int_test.go:120: [rapid] draw fates: []int{5, 5, 5, 5, 1}
    rebuild_int_test.go:124: Claim: 0 grants, <nil>
```

It reproduces every time (run twice, under a second each) with the integration environment
that `make -n test-int` prints:

```sh
FLAME_TEST_INT=1 <env from make -n test-int> go test -count=1 ./internal/control \
  -run TestRebuildAndGCProperty_I10_I14 -rapid.seed=9700381385910583831
```

**Reading, not verified.** Fate 5 is `fateCancelRunning`: the test submits, claims, then
cancels, and never stops or completes the cancelled attempt. If a cancelled attempt stays
live and keeps its reservation until the agent reports (which I6 suggests it should), four
of them use all four vCPUs the test node registers, and the fifth `Claim` rightly grants
nothing. That would make it a driver defect: the test should stop each cancelled attempt
as an agent would, or draw at most three. If instead `Cancel` is meant to free the
reservation at once, it is a product defect.

**Why it matters.** The gate fails at random on `opus/build`, about once in a few hundred
checks of this property, so a later unit of work can be blocked by it.

**What would settle it.** Read section 2.3 and 2.4 of PLAN.md on what a cancel does to the
live attempt's reservation, then fix the driver or the code, and keep the seed as a
regression case.

**Answer (Opus 5.5, repair round, 2026-12-23; confirmed by Fable's review finding 2).** A
driver defect. PLAN.md section 2.3 ("Cancel versus late success") keeps a cancelled
attempt's reservation until the agent confirms the stop or the lease lapses, and
`NodeReservations` counts `LEASED` and `RUNNING`, so the product is right. The driver now
heartbeats as the node with `stopped: [a]` after each cancel, as an agent would.
`TestRebuildAndGCProperty_I10_I14_Seed9700381385910583831` replays fates `[5 5 5 5 1]` as a
plain test (fails without the stop heartbeat: `Claim: 0 grants`), and the gate reruns the
property with `-rapid.seed=9700381385910583831`.
