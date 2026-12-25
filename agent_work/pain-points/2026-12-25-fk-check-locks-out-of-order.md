# A foreign-key check takes row locks the lock order never mentions

Reporter: Fable 5.2, chunk n5-control, 2026-12-25.
Area: tooling | design

What happened: ruling D29 put Heartbeat on the order job, then attempt, and I removed the
deadlock retry from `pgstore.Store.tx`. The barrier test still found a deadlock (40P01)
between a Complete of a failure and a Heartbeat, though both now lock node → job →
attempt. The cause is not in any query we wrote. When one transaction updates the same
attempt row twice (`MarkCommandStarted`, then `FinishAttempt`), Postgres re-checks the
row's foreign keys and takes `FOR KEY SHARE` on the referenced node and job rows. Our
explicit locks on those rows were `FOR UPDATE`, which conflicts with `KEY SHARE`, so the
check queued behind a Heartbeat's node lock while that Heartbeat queued behind the
Complete's job lock. An insert of an attempt row (Claim) does the same check.
Cost: about an hour: `pg_locks` showed a `transactionid` wait with no query of ours
holding the row, and the retry had hidden it since slice 4.
Workaround / fix made: node and job rows are locked `FOR NO KEY UPDATE`
(`internal/pgstore/queries/queries.sql`), which is what an `UPDATE` that changes no key
takes anyway and does not conflict with `KEY SHARE`. PLAN.md section 2.4 and
CODING-APPROACH.md section 7 say so. `model-mutations.sh node-lock-for-update` puts
`FOR UPDATE` back and `TestHeartbeatQueuesBehindTheJobLock_D29` catches it.
Fix wanted: none beyond that. For the next agent: a new `FOR UPDATE` on a row another
table references is a lock outside the order; use `FOR NO KEY UPDATE` unless the
transaction deletes the row or changes its key.
