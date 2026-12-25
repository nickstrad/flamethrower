# Drain-deadline fix (deferred minor A2) — Fable 5.2 (`claude-fable-5-2`) — 2026-12-25

Branch / commits: `fable/drain-deadline`, from `main` 7e9cae8. Brief, report and evidence:
`/root/runs/flamethrower-drain-retry-2026-12-24/` (`build-brief.md`, `build-report.md`,
`evidence/`). Builder seat by Nick's ruling of 2026-12-24 for this item only; the review is
Astra's.

## What was done

The Complete retry at the end of `runGrant` ran on `context.Background()`, so a drain
waited on it after its deadline for up to 51 tries (about five minutes). It now lives in
`Node.completeAttempt` and runs under a node-level context, `Node.completing`, that two
things end: the drain deadline (`drain`, after `killAll`) and the exit after a fence
(`Run`'s error path). The retry is then abandoned at once, a call in flight included,
with a warning that carries the attempt ID and the reason. The attempt is not released,
not reported stopped and not forgotten: it stays in `holding` until the session ends, and
flamed's loss path settles it from the uploaded `outcome.json` (Deregister after a drain;
the session TTL if Deregister does not arrive; the takeover for a superseded agent). A
stop of the attempt or a self-fence does not end the retry, and with no drain it is as
dogged as before. The agent has no metrics, so the log line is the only signal.

Plan change (text only, no invariant): PLAN.md section 2.3 "Late success" and the Drain
bullet of section 2.4 now say that the retry ends at the drain deadline or the exit after
a `superseded` fence and that the loss path then settles the attempt.

Verified: `TestCompleteRetryNeverOutlivesTheNode` (a rapid property over the failure
mode, how the node ends, the deadline, how far into its backoff the retry is, and a stop
of the attempt first) fails on the code before the fix and passes after;
`TestCompleteRetryGoesOnUntilAnsweredWithoutADrain` passes on both. Two mutations added
to `model-mutations.sh`, each caught 3 of 3 runs. The agent property's drain bound lost
its backoff allowance. Gate results are in the report.

Known cost, unchanged in kind: an abandoned Complete of a *failed* outcome is settled by
the loss path as `LOST` / `lost`, not under the outcome's own state and reason (it is
charged once either way). The same happens today when the agent dies at
`agent.before_complete` or the retry runs out of tries.

## Pain points

`agent_work/pain-points/2026-12-25-complete-retry-holds-reregister.md` — an adjacent issue
seen in the code and left alone: after an `expired` fence the re-register waits for the
attempts, and an unanswered Complete can hold it for the whole retry. Read
`agent_work/pain-points/2026-12-23-agent-property-gate-flake.md` and
`agent_work/pain-points/2026-12-23-mutation-repeat-replays-failfile.md` before running the
gate and the mutations; neither needed a change.

## Scripts

`agent_work/scripts/model-mutations.sh` — changed: mutations `complete-outlives-drain`
and `complete-outlives-fence`, and `internal/agent/testdata` added to the directories it
clears of rapid fail files; index line in `agent_work/scripts/README.md` updated with the
run. Reused: `agent_work/scripts/gate.sh`, `agent_work/scripts/check-imports.sh`.

## Knowledge

- `docs/knowledge/operating-flamethrower.md` — what a drain does with an unanswered
  Complete, the log line, and how flamed settles the attempt.
- `agent_work/kb/agent-property.md` — the drain bound without its backoff allowance, why
  the property is not the witness of this fix, and the manual-clock gotcha (wait for the
  heartbeat's first sleep before moving the clock).
- Nothing for the machine store: no environment fact was learned.

## Questions

None new. `agent_work/questions/2026-12-23-deferred-review-minors.md`: item A2 struck, with
a progress note.
