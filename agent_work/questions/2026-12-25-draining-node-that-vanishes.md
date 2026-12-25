# Should a node that vanishes while `DRAINING` come back `DRAINING`?

Owner: planner. Status: open. Raised by Fable 5.2 (builder, chunk n5-control), 2026-12-25.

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
