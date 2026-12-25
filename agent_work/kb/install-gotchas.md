# Installers, units and the production stack: gotchas

Added by Opus 5.5, chunk n2-install, 2026-12-25. Evidence: `make demo-install` runs on vm-1
(logs under `/root/runs/flamethrower-completeness-build-2026-12-25/n2-install-demo-*.log`),
`agent_work/scripts/compose-recreate-probe.sh`.

- **Compose `configs.content` is interpolated and location-free.** `${VAR}` inside an
  inline config is expanded from the environment / `--env-file`, and the container is
  *not* recreated when `docker compose up` runs from a second directory with the same file.
  A relative bind mount (`./deploy/seaweedfs/s3.json`) is recreated every time: the mount
  source is part of the service's config hash. `compose-recreate-probe.sh <old-ref>` shows
  both on a throwaway project. This is how the development `compose.yaml` and the
  production `deploy/compose/compose.yaml` deliver SeaweedFS's S3 identity.
- **SeaweedFS 4.48 `-volume.max=0`** sizes the volume count from free disk / volume size
  (`weed server -h`). `weed s3` also reads `AWS_ACCESS_KEY_ID`/`AWS_SECRET_ACCESS_KEY` as
  admin credentials, but only when no `-s3.config` is given; the inline config is used
  instead so the identity name and actions are explicit.
- **One env file for systemd and Compose.** `control.env` is both `EnvironmentFile=` and
  `docker compose --env-file`: KEY=VALUE, no quotes, no `$` (Compose would interpolate
  it). Generated secrets are hex for that reason.
- **The install manifest lives inside the prefix it records.** Create every directory
  first, then record: recording a parent before the prefix exists failed with
  `mkdir: File exists` in the first demo run (`man_add` used to `mkdir -p` the manifest's
  directory, creating the prefix behind `mkdir_own`'s back). `install-lib.sh` now refuses to
  record before the manifest's directory exists.
- **Driving a `systemctl --user` install from root** (the demo's unprivileged user): after
  `loginctl enable-linger U`, wait for `/run/user/<uid>/bus`, then
  `runuser -u U -- env -i HOME=... XDG_RUNTIME_DIR=/run/user/<uid>
  DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/<uid>/bus bash -c ...`. Add the user to
  `docker` *before* enabling linger: the user manager's groups are fixed when it starts.
  Read a user unit's log as root with `journalctl _UID=<uid> --user-unit flamed.service`.
- **Runtime units for tests**: `--runtime` puts the unit in `/run/systemd/system` and
  `systemctl enable --runtime` links it under `/run/systemd/system/*.wants`, so nothing in
  `/etc` changes. `StateDirectory=` must stay under `/var/lib`, so the node's state
  directory is `/var/lib/flamethrower/<unit name>` even in a scratch install.
- **The flamed unit migrates before every start.** After a database loss it therefore
  serves the empty database by itself within seconds (new epoch, old jobs not found) until
  someone runs the rebuild. The runbook's procedure stops the unit, migrates, rebuilds and
  starts it; `rebuild` on the epoch `serve` already created inserts the missing rows.
- **Editing a queued demo.** `flock ... make demo-install` reads the script only when the
  lock is granted; editing `scripts/demo-install.sh` or `deploy/install/*` while it is
  queued is safe, while it runs is not (bash reads scripts as it goes, and the release is
  built from the tree at step 1).

## `[ test ] && cmd` as the last thing in a loop, under `set -euo pipefail`

The installers run with `set -euo pipefail`. A `for` loop whose last iteration runs
`[ "$t" = d ] && printf …` returns 1 when that test is false; inside a pipeline (`for … done
| sort | …`) pipefail makes the pipeline fail and `set -e` ends the script, after the work
was done. `uninstall_manifest` did this when a manifest's last line was not a directory:
the system-mode uninstall removed everything and exited 1
(`install-control-system-check.sh`, first run). Use `if …; then …; fi` in loops and as the
last command of a function. (Opus 5.5, chunk n2-install, 2026-12-25.)
