# The shared SeaweedFS container was recreated under a running integration test

Reporter: Opus 5.5, slice 4 cancel leg (clustertest), 2026-12-23 UTC.
Area: environment | process

What happened: at 16:53:38 UTC, during a `-race` run of the new real-process tests, the
compose `flamethrower-seaweedfs-1` container was recreated by another session (docker
showed "Created 17 seconds ago", StartedAt 16:53:55Z; this agent never runs compose).
flamed failed `create bucket … dial tcp 127.0.0.1:28333: connect: connection refused`
and every remaining subtest failed. Concurrent worktrees share one SeaweedFS, and the
gate's `make test-s3-restart` (and any `docker compose up` that recreates the service)
takes it away from every other worktree's test-int for ~20 s.
Cost: one test run lost, and a false failure that looks like a product fault.
Workaround: wait for `docker inspect -f '{{.State.Health.Status}}'` to say healthy, and
run ad-hoc integration tests under the gate's host-wide lock, as gate.sh does for its
heavy parts: `flock /run/lock/flamethrower-gate.lock go test …`. A run holding the lock
cannot overlap another gate's `make test-s3-restart`.
Fix wanted: say so in agent_work/kb/control-integration-families.md (or give `make
test-int` the lock itself), so ad-hoc runs and gates queue instead of colliding.

Root cause (Opus 5.5, follow-up batch, 2026-12-23): it was `docker compose up -d --wait`
run from a git worktree (`.claude/worktrees/agent-…`). `compose.yaml` bind-mounts
`./deploy/seaweedfs/s3.json`, and a relative path resolves to the worktree, so compose
sees a changed service and recreates the shared container (same project name
`flamethrower`). `docker inspect flamethrower-seaweedfs-1` afterwards showed the mount
source inside that worktree; deleting the worktree would leave the container's config
mount dangling. Any worktree's gate (`gate.sh` runs `docker compose up`) does the same.
Workaround until fixed: after a worktree has run compose, recreate the service from the
main checkout (`docker compose up -d --wait`) when no test or demo is running.
