# A test queued on the gate lock compiles the tree as it is when the lock frees

Reporter: Opus 5.5, chunk n6, 2026-12-25.
Area: process

What happened: integration tests run under `flock /run/lock/flamethrower-gate.lock go test …`
(the kb's rule, so a demo's `docker compose up` cannot recreate SeaweedFS under them).
On a busy day the lock is held for minutes by other worktrees' demos and gates
(n5-flake's mutation run, n2-install's stack demo), and `go test` only starts, and only
compiles the package and builds `flamed`/`flame` for `internal/clustertest`, once it holds
the lock. Every edit to a Go file made while the command waits is in what gets tested.
I was splitting commits (temporarily removing lines from a file to stage a smaller
commit) while a run was queued, and had to stop editing Go files for the whole wait.
Cost: about 15 minutes of idle waiting across three queued runs, and a near miss: a
temporary edit would have been tested instead of the commit.
Workaround: queue the run, then edit only Markdown and scripts until the log shows the
test started; or test a commit from a scratch worktree (`git worktree add --detach`)
so the working tree is free.
Fix wanted: a helper in `agent_work/scripts/` that snapshots the commit under test into a
scratch worktree before queueing (`git worktree add --detach /tmp/… HEAD`, run there,
remove after), so a queued run is pinned to a commit.
