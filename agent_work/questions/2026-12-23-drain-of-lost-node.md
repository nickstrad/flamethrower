# Should `flame node drain` of a node that is not ACTIVE be refused, or remembered?

Owner: planner. Status: open. Raised by Opus 5.5 (strengthening step 3, agent property),
2026-12-23.

**Question.** `pgstore.Store.Drain` returns success and changes nothing when the node is
not `ACTIVE` (`internal/pgstore/membership.go`, `if n.State != ACTIVE { return nil }`).
After a control-plane outage longer than the session TTL the node is `LOST` until its
agent registers again, and `Register` sets the node back to `ACTIVE`
(`UpdateNodeSession`). A drain issued in that window answers 200 and is forgotten: the
agent comes back, keeps claiming, and never leaves.

**Why it matters.** The operator sees success for a drain that will never happen. PLAN.md
section 2.4 says drain "moves the node to DRAINING"; it does not say what a drain of a
`LOST` node means. Idempotence for `DRAINING` and `LEFT` is right; for `LOST` it hides the
request.

**What would settle it.** A planner ruling: refuse (409 `node_not_active`, the CLI says
so), or record the drain so the next register of that node starts `DRAINING`. The agent
property (`internal/agentprop`) found this; it now waits for an accepted heartbeat before
draining, so it does not depend on the answer.
