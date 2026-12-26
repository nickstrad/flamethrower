# Open questions

One file per question in this folder, named `YYYY-MM-DD-short-slug.md`: the question, why
it matters, what would settle it, who can settle it (`owner` = Nick, `planner` = Fable,
`agent`), status, and attribution. Answered questions move to `answered/` with the answer
and its source.

## Open

- Owner questions raised by the plan are listed in [PLAN.md](../../PLAN.md) section 11 and
  are not repeated here. File a question here when work turns up a new one.
- [2026-12-25-stop-report-lost-when-session-ends-first.md](2026-12-25-stop-report-lost-when-session-ends-first.md)
  (`planner`): a stop report queued for the next heartbeat is dropped when the agent shuts
  down or its session ends first; the attempt is settled the same, only its reason differs.
- [2026-12-25-claim-loop-starts-grants-while-self-fenced.md](2026-12-25-claim-loop-starts-grants-while-self-fenced.md)
  (`planner`): a grant that lands while the agent is self-fenced is started and killed at
  the watch's next tick; should the claim loop refuse it instead?
