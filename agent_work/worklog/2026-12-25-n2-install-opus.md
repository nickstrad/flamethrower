# n2-install — Opus 5.5 — 2026-12-25

Branch / commits: `completeness/n2-install`, from `completeness/n2-code` (835f6cd); the
commits are listed by `git log 835f6cd..completeness/n2-install` (compose fix 993f6f1,
layout c44f340, deploy and docs, then this agent_work commit).

## What was done

- `make release` (`scripts/build-release.sh`): a release directory and tarball with the
  four stamped static binaries, `flame-stack`, `pins.env`, the units and env examples, the
  production compose file, both installers, the runbook and `SHA256SUMS`.
- D35: `deploy/install/install-node.sh` (root): download or offline paths, every artifact
  checked against `pins.env` before anything is installed, install under a prefix
  (default `/opt/flamethrower`), `preflight --jailed --remote`, enable only on `PASS`,
  idempotent rerun (upgrade, token change), `--uninstall` by manifest.
- D39: `deploy/install/install-control.sh --system|--user`, `deploy/compose/compose.yaml`
  (own project, loopback Postgres, S3 on the advertised address, credentials and sizing
  from a generated 0600 `control.env`), units `flamed-stack.service` and
  `flamed.service` (health wait, migrate, serve, restart for ever) in system and user
  form, `flame-stack`, `--rotate api|join`.
- `flame preflight` / `run-local` choose pins and images by layout (`internal/cli/layout.go`,
  property-tested); preflight prints a `layout` INFO row.
- The shared development store is no longer recreated by another worktree's `up`:
  inline S3 identity in `compose.yaml`, `scripts/deps-up.sh` used by every demo and the
  gate. Shown on a throwaway project by `compose-recreate-probe.sh` and on the shared
  stack from two worktrees (report).
- `docs/runbook.md`; `make demo-install` (`scripts/demo-install.sh`): user-mode control
  plane as a created unprivileged user, node bootstrap, a jailed job, lock-loss restart,
  database lost and rebuilt, store status, token rotation, upgrade to a rebuilt release,
  pin and preflight negative legs, uninstall with nothing left. Results and logs: report.

## Pain points

- Moved `agent_work/pain-points/resolved/2026-12-23-shared-seaweedfs-recreated-mid-test.md`
  to resolved, with the fix and its evidence.
- Added `agent_work/pain-points/2026-12-25-moving-a-pain-point-breaks-old-work-logs.md`:
  the move above failed `check-agent-work` on the inherited n2-code work log, after the
  rest of the gate had passed; that log's path is updated.
- My own bugs, written up in `agent_work/kb/install-gotchas.md` rather than as pain
  points: the system-mode check's first run caught the uninstall exiting 1 under
  `pipefail` after it had done its work (fixed in 886b6ad).
- The other costly surprise of this chunk (the install manifest recorded before its
  directory existed, `mkdir: File exists` on the first demo run) was my own bug, fixed in
  `install-lib.sh` and written up in `agent_work/kb/install-gotchas.md` for whoever
  touches the installers next. Waiting on the gate lock behind the orchestrator's gate cost
  about 20 minutes and is the lock working as designed.

## Scripts

- Added `agent_work/scripts/compose-recreate-probe.sh` (indexed): the recreate check on a
  throwaway Compose project, with a negative leg on an old ref.
- Added `agent_work/scripts/install-control-system-check.sh` (indexed): the system-mode
  install (root, DynamicUser flamed, runtime units, scratch prefix) with a lock-loss restart
  and a purge uninstall; the demo covers user mode.
- Changed `agent_work/scripts/gate.sh`: its two `docker compose up` calls are now
  `scripts/deps-up.sh`. Product scripts added outside `agent_work/`:
  `scripts/deps-up.sh`, `scripts/build-release.sh`, `scripts/demo-install.sh`,
  `deploy/install/*`. Reused `scripts/lib-demo.sh` helpers in the new demo.

## Knowledge

- Added `agent_work/kb/install-gotchas.md` (indexed in `agent_work/kb/README.md`).
- Updated `agent_work/kb/clustertest.md` (deps-up is now safe from a worktree).
- Updated `docs/knowledge/operating-flamethrower.md` (installed layout section),
  `docs/knowledge/demo-oracles.md` (Install section), `docs/runbook.md` (new), README,
  PLAN.md 4.2, 5 and 6.1 (D35, D39), CODING-APPROACH.md's layout block.
- Machine store: nothing; the facts are about this repository's scripts. The download
  cache `/var/tmp/flamethrower-install-cache` used by `make demo-install` is named in the
  demo's header and README.

## Questions

- `agent_work/questions/2026-12-25-unit-serves-empty-database-after-loss.md` (planner):
  the flamed unit migrates and serves an empty database after a loss until a rebuild.

## Diagrams

- `docs/diagram/containers.md`: the flamed, Postgres, object store and flame-agent rows
  now name the production Compose file, the units and the installers, and the note under
  the boxes says the installers add no box or arrow. No drawing changed: the installers
  and units change how the same processes are started and supervised, not what connects
  to what, and no trust boundary moves (Postgres stays loopback-only, nodes still dial
  out only). `deploy/seaweedfs/s3.json`, cited before, is gone.
