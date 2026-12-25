# Should a node that vanishes while `DRAINING` come back `DRAINING`?

Owner: planner. Status: answered 2026-12-25. Raised by Fable 5.2 (builder, chunk n5-control), 2026-12-25.

**Question.** Ruling D27 remembers a drain asked of a `LOST` node. It does not cover a
node that was drained while `ACTIVE` and then went `LOST` before it deregistered (its
agent was cut off past the session TTL in the middle of the drain). As built, that node
row is `LOST` with no `drain_requested` mark: the mark is set only by a `Drain` call that
finds the node `LOST`. If the agent returns, Register starts it `ACTIVE` and it claims
work again. The operator's drain was accepted and then lost with the session.

**Why it matters.** It is the same promise D27 makes, missed by one ordering: drain,
then vanish, instead of vanish, then drain. An operator who drained a node and saw
`was ACTIVE: draining now` has no reason to ask again. Against that: the agent that was
told to drain keeps draining after it is fenced only if it remembers that across its
re-register, which it does not today (`internal/agent/node.go` registers a new session
and learns `draining` only from a heartbeat reply), so the fix is on the control-plane
side: `ExpireSessions` would set `drain_requested` when the node it marks `LOST` was
`DRAINING`.

**Evidence.** `internal/pgstore/membership.go`: `ExpireSessions` moves `ACTIVE` and
`DRAINING` nodes to `LOST` through `SetNodeState`, which clears `drain_requested`;
`register` starts the node `ACTIVE` unless the mark is set. The control model
(`internal/control/model_int_test.go`, `doRegister`) encodes today's answer, so a change
is a model change too. The ruling's text ("of a `LOST` node it records `drain_requested`")
was built as written; nothing was redesigned.

**What would settle it.** A planner line in PLAN.md section 2.4: either "a `DRAINING`
node that expires keeps its drain" (one query change, one model edge, one coverage
event), or "a drain ends with its session; ask again". PLAN.md section 2.4 states the
second today, citing this file.

## Answer (Fable 5.2, planner, 2026-12-25)

**Yes: a node that vanishes while `DRAINING` returns `DRAINING`.** The ruling arrived
after the first build, with Astra's review of it (finding 6), which also found a second
return path the question had missed. Both are ruled the same way:

- The reaper ends a `DRAINING` node's session: the node is `LOST` and keeps the drain as
  the `drain_requested` mark, spent at its next Register (the session starts `DRAINING`).
- A restarted agent supersedes its `DRAINING` session before the reaper runs: the new
  session starts `DRAINING` as well.

Either way the returning session gets a fresh drain deadline, is granted nothing and can
deregister; only `LEFT` (Deregister or evict) ends a drain. PLAN.md section 2.4 and D27's
row in section 13.1 say so.

Built in the repair round of chunk `n5-control` (Fable 5.2, 2026-12-25):
`pgstore.Store.ExpireSessions` writes the mark, `register` carries a takeover,
`SetNodeState` takes the mark as a parameter. Tests:
`internal/control/review_findings_int_test.go`
(`TestDrainingNodeThatVanishesReturnsDraining_D27`,
`TestTakeoverOfADrainingSessionStaysDraining_D27`,
`TestEvictDropsADrainKeptAcrossAVanish_D27`); the control model's `drain-vanish` action
and two required coverage events. The text above this section describes the code before
the answer.
