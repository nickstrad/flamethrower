# The agent property failed healthy code: "still running 8.75s after the last accepted heartbeat"

Reporter: Opus 5.5, chunk fence-oracle (from the orchestrator's diagnosis of the red
Actions run), 2026-12-25.
Area: code (test harness)

What happened: Actions run 51859208543 on `main` (cbe2533, the n6 merge) failed
`TestAgentAgainstControlPlane/drain`, seed 16375349014140196050, on a hosted runner:

    self-fence (PLAN.md 2.4, review a2): VM … of instance 7 still running 8.75s after the
    last accepted heartbeat (SelfFence 8s)

Its rerun passed; vm-1's gates and repeats had never shown it. **The signature:** the
self-fence message with exactly `8.75s` (the first clock step past the oracle's 8.5 s
bound) on code whose watch works. A VM granted while the agent was fenced started during
an action's last clock step, after the watch's tick for that step. `checkSelfFence`
forgave it "one more watch tick" by failing only when the VM was late on two *calls* in a
row, and `w.check()` calls it again after every action at the *same* clock time, so the
second call had no watch tick before it. Whether the grant beats the watch inside the
step is goroutine order, so a seed replays the draws and not the failure.
Diagnosis: `/root/runs/flamethrower-completeness-build-2026-12-25/ci-n6-red/diagnosis.md`.
Cost: one red run on `main`, a rerun, and a chunk.
Workaround: rerun once.
Fix wanted: count the allowance per clock step.

Resolved: chunk fence-oracle (branch `completeness/fence-oracle`, commit 0eb3b1c) — the
allowance is `fenceAllowance` in `internal/agentprop/agent_int_test.go`: a call at an
unchanged clock time neither fails nor spends it; a VM late at two distinct clock steps
still fails. Witness `TestSelfFenceOracleSecondCallAtOneClockTime` reproduces the red
run's exact message on the code before; the seed is pinned in `make test-seeds`. A
self-fence failure at 8.75 s after this lands is not this defect: read it as real.
