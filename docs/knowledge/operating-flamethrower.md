# Operating Flamethrower: binaries, configuration, routes (slices 2–7)

Verified 2026-12-23 on vm-1 by the slice harnesses `scripts/demo-s2.sh` … `demo-s7.sh`
(Opus 5.5 build, branch `opus/build`; drain, lock-loss, health and probe behaviour from
the repair round the same day). This is the contract a caller may rely on; the
design is PLAN.md.

## Versions (D38, chunk n2-code, 2026-12-25)
Every binary answers `--version` with one line, `<cmd> <version> (commit <commit>,
protocol <n>)`: `flame`, `flamed`, `flame-agent`, and `flame-init` (which need not be PID 1
for it). `make build` and `make cross` stamp `git describe --tags --always --dirty` and
the full commit with `-ldflags -X` (`internal/version`); a build without the stamp prints
`devel` and the commit Go recorded, or `unknown` with none (a tree without git). The
protocol number is 1 (PLAN.md D38). Register carries `agent_version` and `protocol`;
`flamed` refuses another protocol number with `409` `conflict`/`protocol_mismatch`,
`retryable: false`, a message naming both numbers, and nothing recorded. An agent that
sends neither field (built before D38) is protocol 1 and its version is recorded as `""`
(`-` in tables). `flamed` logs `agent version differs from flamed's` (warn) for every
Register whose version is not its own, old agents included. The version is on the node row
(`nodes.agent_version`, migration 00003), in `GET /v1/nodes` and the node rows of
`GET /v1/status` (`agent_version`), and in the `VERSION` column of `flame node ls` and
`flame top`. Upgrade `flamed` before its agents: a `flamed` from before D38 decodes
Register strictly and answers a new agent's two extra fields with `400` `validation`,
which the agent retries.

## Installed layout (D35, D39, chunk n2-install, 2026-12-25)
Procedures: [docs/runbook.md](../runbook.md). Verified on vm-1 by `make demo-install`.

- **Release** (`make release`, `scripts/build-release.sh`): `bin/` (`flame`, `flamed`,
  `flame-agent`, `flame-init`, `flame-stack`), `pins.env`, `compose/compose.yaml`,
  `deploy/systemd/`, `images/x86_64/{rootfs.ext4,image.json}` (no kernel), the two
  installers and `install-lib.sh`, `docs/runbook.md`, `VERSION`, `SHA256SUMS` (every file;
  both installers check it before installing).
- **Node** (`install-node.sh`, root): `/opt/flamethrower/{bin/{flame,flame-agent,firecracker,jailer},pins.env,VERSION,images/x86_64/{vmlinux,rootfs.ext4,image.json},preflight.txt}`,
  `/etc/flamethrower/agent.env` (0600), `/etc/systemd/system/flame-agent.service`, state
  `/var/lib/flamethrower/agent` (0700), slot locks `/run/lock/flamethrower-vm-slots`,
  download cache `/var/cache/flamethrower`. Manifest: `/opt/flamethrower/.install-manifest-node`
  (`f` file, `d` directory created, removed if empty, `D` tree owned, `u` unit).
- **Control plane** (`install-control.sh`): `--system` uses `/opt/flamethrower`,
  `/etc/flamethrower/control.env`, `/etc/systemd/system/{flamed,flamed-stack}.service`
  (flamed as a `DynamicUser`); `--user` uses `~/.local/share/flamethrower`,
  `~/.config/flamethrower/control.env`, `~/.config/systemd/user/`. Manifest
  `<prefix>/.install-manifest-control`; a node and a control plane may share a prefix.
- **`control.env`** is both flamed's `EnvironmentFile=` and Compose's `--env-file`, so it
  holds KEY=VALUE lines with no quotes, spaces or `$`. Keys beyond flamed's own:
  `FLAME_STACK_PROJECT`, `FLAME_PG_PASSWORD`, `FLAME_PG_PORT`, `FLAME_S3_BIND`,
  `FLAME_S3_PORT`, `FLAME_S3_VOLUME_SIZE_MB`, `FLAME_S3_VOLUME_MAX`,
  `FLAME_ADVERTISED_URL`. `FLAME_PG_URL` and `FLAME_S3_ENDPOINT` are rewritten from the
  others on every install run.
- **Units.** `flamed-stack.service`: oneshot, `flame-stack up` (Compose `up -d --wait`),
  `ExecStop` stops the containers, `Restart=on-failure` every 10 s (Docker may not be up yet
at boot; a user unit cannot order itself after `docker.service`). `flamed.service`:
`Wants=`/`After=` the stack (not `Requires=`, so a failed stack start does not leave flamed
down for good);
  `ExecStartPre` `flame-stack wait` (both health checks) then `flamed migrate`;
  `ExecStart` `flamed serve`; `Restart=always`, `RestartSec=2`, `StartLimitIntervalSec=0`.
  Consequence worth knowing: after the database is lost the unit migrates the empty
  database and serves it by itself; the runbook's rebuild procedure stops it first.
- **`flame-stack --env control.env`** `up | wait | stop | down | purge --yes | status | psql
  | store-status | vacuum | compose ...`; refuses the project name `flamethrower`.
- **`flame preflight` / `flame run-local` layout**: `FLAME_HOME`; else `pins.env` beside
  the binary's `bin/`; else a checkout (`images/pins.env` in the working directory); else
  `/opt/flamethrower`. `--pins` and `--image-dir` (preflight), `--image` (run-local)
  default from it; preflight prints it as the `layout` INFO row.

## flamed
`flamed migrate | serve | rebuild | gc [--delete] [--wait D]`, `flamed --version`.
Configuration is the environment; secrets may come from `NAME_FILE` pointing at a 0600
file (`internal/secret`).
`serve` refuses to start, before it opens anything, while `FLAME_JOIN_TOKEN` or
`FLAME_API_TOKEN` is empty (D37); the error names each empty one. `--dev-no-auth` serves
anyway, leaving that surface unauthenticated, and logs a warning saying so: for
development only. `migrate`, `rebuild` and `gc` need no tokens.

| Variable | Meaning |
|---|---|
| `FLAME_PG_URL` (secret), `FLAME_PG_SCHEMA` | Postgres; a schema per deployment/test run |
| `FLAME_S3_ENDPOINT`, `FLAME_S3_ADVERTISED_ENDPOINT`, `FLAME_S3_BUCKET`, `FLAME_S3_PREFIX`, `FLAME_S3_REGION` | object store; signed URLs carry the advertised endpoint |
| `FLAME_S3_ACCESS_KEY`, `FLAME_S3_SECRET_KEY` (secrets) | object store credentials |
| `FLAME_JOIN_TOKEN`, `FLAME_API_TOKEN` (secrets) | agents' and CLI's bearer tokens; both required by `serve` unless `--dev-no-auth` (D37) |
| `FLAME_LISTEN` (127.0.0.1:7700), `FLAME_METRICS_LISTEN` (127.0.0.1:27790; empty disables) | API and `/metrics` |
| `FLAME_LEASE`, `FLAME_SESSION_TTL`, `FLAME_HEARTBEAT`, `FLAME_ADMIT_TIMEOUT`, `FLAME_SIGNED_TTL`, `FLAME_EVENTS_RETENTION` | timing (harnesses shorten admit and signed-URL lifetimes) |
| `FLAME_MAX_SUBMITS` (16), `FLAME_SUBMIT_RATE` (50/s), `FLAME_SUBMIT_BURST` (100), `FLAME_MAX_CLIENT` (64) | admission (slice 8): concurrent submits, submit token bucket, concurrent client requests of any kind; 0 disables a bound. Over a bound: immediate 429 `overload`/`overloaded`, `retryable: true`, `Retry-After`, before the handler runs (no row, no spec). Agent routes are never limited |
| `FLAME_CRASH_AT` | comma-separated crash points (`internal/crashpoint`, exit status 86) |

- Connection timeouts (`httpapi.DefaultTimeouts`): headers within 10 s, whole request
  within 30 s, keep-alive 120 s; no write timeout (long-poll claims, log follows).
- `serve` holds a Postgres advisory lock (key derived from the schema) **shared**;
  `gc --delete` holds it **exclusively**, then waits the signed-URL lifetime before marking.
  Each refuses to start while the other holds it. The lock lives on one Postgres session:
  `serve` checks it at the reaper period and **exits non-zero** if it is gone (Postgres
  restarted, the backend was terminated), so a supervisor must restart `flamed`;
  `gc --delete` re-checks it before the first delete and after every 16 deletes, and
  stops (exit non-zero, reporting how many it deleted) if it is gone. The
  `flamed serving` log line names the lock's backend (`serve_lock_backend`).
- `GET /v1/healthz` answers 200 only when Postgres and the bucket answer (3 s bound);
  otherwise 503 with `status: degraded` and the failing side named.
- `rebuild` on an empty (migrated) schema starts a new epoch and writes the PLAN 3.2
  projection; repeating it changes nothing. Run it before `serve`.
- `rebuild` is **best effort by policy** (Nick's ruling on lead L237-1, 2026-12-23). A
  spec.json or result.json it cannot read is listed as `unreadable:` and counted, and
  rebuild still exits 0: an unreadable spec inserts no row; an unreadable result leaves
  the job `PENDING`. The ruling's reason: "durability is delegated to the object store
  and Redpanda" (no Redpanda component exists in this repository yet; the object store
  is today's durable record), so a document the store returns damaged is the store's
  failure, not a reason for rebuild to refuse to start the cluster again. The operator's signal is the `unreadable`
  count and lines, and `flame debug audit`, which fails on the damaged documents (Sol's
  `s7-damage` case: rebuild 0, audit 1, for each of output.tar, outcome.json, spec.json
  and result.json truncated). Do not make rebuild exit non-zero on unreadable documents
  without a new ruling.
- Crash points: flamed `submit.after_intent`, `submit.after_spec`, `decide.after_intent`,
  `decide.after_result`, `complete.after_charge`, `loss.before_charge`; agent
  `agent.before_upload`, `agent.before_outcome`, `agent.before_complete`,
  `agent.after_session_file` (the session file, written before Register, names the new
  session and the sessions that may still be live; flamed has not seen the new one, and a
  restart supersedes the one that is live) and `agent.after_register` (flamed accepted the
  new session; the file still lists it first, and a restart supersedes it at once). Since
  chunk n5-agent neither waits out the session TTL (PLAN.md section 13.1). The last two
  are reached at every registration, including the one after an `expired` fence.
  `internal/agentprop` drives all five in process.

## flame-agent
Flags or environment (`deploy/systemd/agent.env.example`): `FLAME_URL`, `FLAME_STATE_DIR`,
`FLAME_NODE_NAME`, `FLAME_VCPUS`, `FLAME_MEM_MIB`, `FLAME_DISK_MIB`, `FLAME_CACHE_MIB`,
`FLAME_DISK_RESERVE_MIB`, `FLAME_FIRECRACKER`, `FLAME_LAUNCHER` (sdk|config-file),
`FLAME_JAILER` (jailer path; unset = the `jailer` beside `FLAME_FIRECRACKER`; `off` = run
VMMs unjailed), `FLAME_JAILER_SHA256` (the digest the jailer must have; default the pin in
`images/pins.env`, carried in the binary), `FLAME_JAIL_UID`, `FLAME_JAIL_GID` (0 = 64000;
[jailer.md](jailer.md)),
`FLAME_CGROUP_ROOT` (`self` under systemd `Delegate=yes`), `FLAME_ALLOW_NO_VM=1`,
`FLAME_JOIN_TOKEN` (secret). Flags only: `--dev-no-auth`, `--version`.
- Refuses to start without usable KVM and Firecracker unless `--allow-no-vm` (then it has
  no `firecracker` capability and is granted nothing).
- Jails every VMM by default (D36). With the jailer on, refuses to start when it is not
  root, the jailer is missing or not executable, or the jailer's SHA-256 is not the
  expected digest; each error names the fix, `--jailer=off` among them. `--allow-no-vm`
  starts no VMM, so it checks no jailer. With the jailer on, the blob cache's entries are
  mode 0440, owner root, group the jail gid (the cache directory stays 0700), so a jailed
  attempt hard-links its kernel and rootfs into the chroot instead of copying ~110 MB; with
  it off, entries are 0600 again at the next start.
- Refuses to start with an empty `FLAME_JOIN_TOKEN` unless `--dev-no-auth` (D37), for a
  `flamed` that also runs `--dev-no-auth`.
- `FLAME_DISK_RESERVE_MIB` defaults to 2048 (PLAN.md section 4, step 3).
- Exit status 3: superseded by another process on its identity, the identity is busy
  (a stale copy of the state directory), another agent on this host already uses the
  cgroup root of this node name (locked under `/run/lock/flamethrower-agent-cgroups/`), or
  `flamed` refused its protocol number (`protocol_mismatch`, D38: Register is sent once,
  not retried, and the message names both numbers).
  systemd must not restart it (`RestartPreventExitStatus=3`).
- SIGTERM drains: no new grants, running attempts finish (60 s), the rest are released
  (ABANDONED, not charged), then it deregisters (node `LEFT`) and exits 0.
- `flame node drain` does the same from the control plane: the next heartbeat answer
  says `draining` with `drain_ms` (time left to the node's drain deadline, 60 s after the
  call), and the agent drains until then, releases the rest, deregisters and exits 0.
- Self-fence: a watchdog kills every VM once no heartbeat has been accepted for 8 s,
  whatever the heartbeat call is doing.
- Every agent crash or supersession charges the attempts it held (PLAN D10) — harnesses
  that crash agents must not leave other jobs on that node.
- Live logs: the console is sealed into a segment every 2 s and uploaded at once.
- Each running attempt has a guard: a `/bin/sh -c 'if read -r _; …'` process in its own
  session, a child of the agent, outside the attempt cgroup (PLAN.md section 2.4). If the
  agent dies (SIGKILL, crash point, OOM), the guard kills the attempt cgroup, retries its
  removal until the cgroup is gone (a dying VMM keeps it busy for a moment after it leaves
  `cgroup.procs`; 30 s at most), and removes `attempts/<attempt_id>/`, so a node left
  down keeps nothing. If the cgroup is still there after 30 s the guard writes
  `flame-agent attempt guard: cannot remove cgroup …` to the agent's stderr (its journal
  under systemd) and the next start's sweep removes it or fails loudly. Do not kill guards by hand: one killed while its agent lives only
  loses that protection; one killed after its agent died leaves the state to the next
  start's sweep. Under the systemd unit the final kill of the unit's cgroup may take them
  too; `Restart=on-failure` then sweeps.

## Routes added beyond PLAN 2.5's core set
- `POST /v1/blobs/uploads` also returns a signed `get` for each digest already stored
  (`flame preflight --remote` reads its fresh random probe back with it).
- `GET /v1/jobs/{job_id}/attempts/{attempt_id}/logs?after=N` → `{segments:[{seq,get}]}`
  (API token); `flame job logs -f` polls it.
- `GET /v1/status` (API token) → snapshot for `flame top`.
- `GET /v1/gc` (API token) → what offline GC would delete (`flame gc`).
- `GET /metrics` on its own listener (no token; bind it to loopback).

## CLI behaviour worth knowing
- `flame job submit` prints `job_id` to stderr before sending and resends the same request
  on infrastructure errors and on 429 overload, up to 30 times with growing pauses
  (idempotent by job ID, I11).
- `flame debug audit [--expect FILE] [--blobs]`, `flame debug bucket-ls [PREFIX]` and
  `flame debug bucket-cat KEY` read Postgres and the bucket directly with flamed's
  environment: the harness oracle. The audit compares each row's spec columns with
  `spec.json` and, for a terminal row, state, reason, winner, exit code, `decided_at` and
  the decision bytes with `result.json`. What each demo checks against the plan:
  [demo-oracles.md](demo-oracles.md).
