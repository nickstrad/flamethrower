# Drain-deadline fix, repair round — Fable 5.2 (`claude-fable-5-2`) — 2026-12-25

Branch / commits: `fable/drain-deadline`, on top of 4d85f15. Brief, review, report and
evidence: `/root/runs/flamethrower-drain-retry-2026-12-24/` (`repair-brief.md`,
`review-report.md`, `repair-report.md`, `repair-evidence/`). One repair round after
Astra's review; Astra's confirm review has the final call.

## What was done

All four findings were accepted and fixed; none was disputed.

- Finding 1 (the settlement claim was too wide). Confirmed by reading `settleLost`,
  `ReaperTick` and `Deregister` and by running Astra's probe again: the loss path reads
  an attempt's outcome once, when it declares the attempt `LOST`; an attempt already
  settled `LOST` before its outcome landed depends on `Complete`, and abandoning the
  retry gives that success up. No behaviour change: the retry is not extended past the
  deadline. **Plan change (text only, no invariant):** PLAN.md section 2.3 gained "When
  the outcome is read", which states the two cases and that the second is accepted for
  ordinary drains as well as takeovers; the Drain bullet of section 2.4 follows it. The
  comment on `completeAttempt`, the abandon log line (new attributes `outcome` and
  `next`, replacing `settled_by`) and the operating note say the same.
- Finding 2 (the witness synchronised on sleeps). The driver in
  `internal/agent/complete_abandon_test.go` no longer sleeps or polls. It blocks on
  events and finishes a clock step only when the loops that step woke have armed their
  next sleep. A drawn `slow-reply` holds a heartbeat reply that carries news until the
  driver has seen it chosen. Fails on the code before the fix, passes after, passes with
  every stop-carrying reply 60 ms late (the review's overlay, rebuilt for the new file),
  passes under `-race`, 2000 cases; both mutations caught 3 of 3.
- Gate: **not green.** Three runs of `make gate`, all `GATE: FAIL` at `make test-int`:
  run 1 on `TestLeftDownNodeKeepsNoAttemptState` (unexplained; pain point below), runs 2
  and 3 only on the known `TestAgentAgainstControlPlane` coverage flake. Details in the
  repair report.
- Nit 3: the operating note no longer says a drain ends on its deadline whatever flamed
  does (Release and Deregister still follow, each one bounded call), and the retry is
  given as up to 52 calls and 51 backoffs.
- Nit 4: the operating note says what a failed outcome settled by the loss path leaves on
  the attempt row.

## Pain points

- `agent_work/pain-points/2026-12-25-gate-drops-failed-test-output.md` — new: the first
  gate run of this round failed on `TestLeftDownNodeKeepsNoAttemptState` (not the known
  flake, and not on this change's path) and the gate had discarded the test's failure
  text, so the failure could not be explained.
- `agent_work/pain-points/2026-12-25-complete-retry-holds-reregister.md` — updated (the
  retry count).
- The other thing that cost time, a test that took "the fake answered" for "the agent
  acted", was my own defect and is written up in the kb entry below, where the next
  author of a manual-clock test will look.

## Scripts

`agent_work/scripts/model-mutations.sh` — reused (`--repeat 3 complete-outlives-drain
complete-outlives-fence`, both caught 3 of 3); index line's last-run note updated in
`agent_work/scripts/README.md`. Reused `agent_work/scripts/gate.sh`. None added: the Go
overlays used for the before-fix and delayed-reply runs are one-off probes and stay in
the run directory.

## Knowledge

- `docs/knowledge/operating-flamethrower.md` — the drain bullet: what the abandon line
  means, the two cases for the outcome, what still follows the deadline, the retry
  count, what a failed outcome leaves on the row.
- `agent_work/kb/agent-property.md` — how to drive the node on a manual clock without
  waiting for quiet: wait for the loop's next sleep, hold replies explicitly.
- Nothing for the machine store: no environment fact was learned.

## Questions

`agent_work/questions/2026-12-25-abandoned-complete-of-a-settled-lost-attempt.md` —
`owner`: whether giving up a late success at a drain deadline stands for good, or a
second way to read a settled `LOST` attempt's outcome is wanted.
