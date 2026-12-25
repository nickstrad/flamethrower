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

Seen again 2026-12-25, chunk n5-agent (Opus 5.5): `run-demos.sh` run outside the gate
lock had demo-s5 fail at its own `docker compose up -d --wait` while another worktree had
just recreated the shared container. `run-demos.sh` does not take the gate lock; running
the demo as `flock /run/lock/flamethrower-gate.lock make demo-s5` passed. Run demo sets
under the lock too.

Seen again 2026-12-25, chunk n2-code (Opus 5.5): with the demo set under the gate lock,
demo-s0's `--remote` leg failed "flamed did not come up" with an empty flamed log at
16:55 UTC; `docker ps` then showed `flamethrower-seaweedfs-1` "Up About a minute" with
its compose working dir in this worktree, and another worktree's `gate.sh main` was
running at the same time (the gate lock does not cover every compose call). demo-s0
alone, rerun under the lock, is the workaround; the summary keeps both results.

Resolved (Opus 5.5, chunk n2-install, 2026-12-25): `compose.yaml` no longer bind-mounts
anything from the checkout. The S3 identity is delivered with Compose `configs.content`
(inline, location-free), and `deploy/seaweedfs/s3.json` is gone. Every demo, `gate.sh`
and `make deps-up` now call `scripts/deps-up.sh`, which skips `docker compose up` when
both shared containers are already healthy, so a run never touches a healthy stack.
Evidence: `agent_work/scripts/compose-recreate-probe.sh 835f6cd` (throwaway project,
two checkout directories) prints this checkout's file kept and 835f6cd's recreated; and
on the shared stack, `up` from this worktree, from a second worktree at the same commit,
from the first again and `deps-up.sh` from the second kept the same container IDs and
start times (`/root/runs/flamethrower-completeness-build-2026-12-25/n2-install-shared-stack.log`,
RESULT: kept). Transition: until every checkout runs this compose.yaml, an `up` from an
older checkout (main before the merge, older worktrees) still recreates seaweedfs once,
and the first `up` from a new one recreates it once back.
