# Two chunks add migrations at once: 00002 (n5-control) and 00003 (n2-code)

Raised by: Opus 5.5, chunk n2-code, 2026-12-25. Owner: planner (orchestrator, at merge).
Status: open.

**Question.** Chunk n5-control adds `internal/pgstore/migrations/00002_drain_requested.sql`
and sets `pgstore.SchemaVersion = 2`; chunk n2-code adds `00003_agent_version.sql` and sets
`SchemaVersion = 3`. Whichever lands second must keep `SchemaVersion = 3` and both files.
If n2-code lands first, a database migrated by that `main` is at version 3 without 00002;
goose then refuses the later `migrate` with "found 1 missing migrations" (goose v3's
default, no `WithAllowMissing`).

**Why it matters.** Only for a database that outlives the merge window. Every test, demo and
gate run migrates a fresh schema, so none is affected. vm-1 runs no long-lived Flamethrower
database today; the N1 cluster leg (nickstradlab) will.

**What would settle it.** Land n5-control before n2-code (then nothing is needed), or, if
n2-code lands first, drop and re-migrate any schema created in between before n5-control
lands. Renumbering n2-code's file to 00002 after n5-control lands is the other way.

**Evidence.** `git show origin/completeness/n5-control:internal/pgstore/pgstore.go | grep
SchemaVersion` → `const SchemaVersion = 2`; n2-code's `internal/pgstore/pgstore.go` →
`SchemaVersion = 3`, with a comment naming 00002 as n5-control's.
