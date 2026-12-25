# After a database loss the flamed unit serves the empty database by itself

Raised by: Opus 5.5, chunk n2-install, 2026-12-25. Owner: planner. Status: open.

**What happens.** D39 has the unit run `flamed migrate` before every `flamed serve`, and
restart `flamed` after any exit. When Postgres loses its data (the harness removes the
container and its volume, `scripts/demo-install.sh` step 6c), `flamed` exits on the lost
lock, the unit restarts it, `migrate` creates an empty schema, and `serve` starts a new
epoch ("new database") on it, within seconds and with nobody asked. Until someone runs
`flamed rebuild`, every job before the loss is `not_found`, listings are empty, and new
submits are accepted. The runbook's procedure ("The database is lost") stops the unit,
migrates, rebuilds and starts it again; the rebuild inserts the missing rows into the epoch
`serve` created, the audit passes, and the agents re-register (all shown in the harness).

**Why it matters.** A resend of a job submitted before the loss, arriving in that window,
is checked against an empty `jobs` table. Whether that can create a second job beside the
spec already in the bucket depends on the submit path's create-if-absent on `spec.json`
(PLAN.md 2.3), which should refuse it; it was not tested here. Operators also see an empty
cluster rather than a refusal.

**Options.** (a) Keep it, as built: the runbook covers recovery. (b) Have `flamed serve`
refuse to start on a database with no epoch when the bucket already holds an epoch
record, naming `flamed rebuild`; the unit then loops on that refusal until the operator
rebuilds, which is the procedure anyway. (b) is a small change in `cmd/flamed` or
`control.Service.Start` and outside this chunk (no product code beyond layout was in its
scope).
