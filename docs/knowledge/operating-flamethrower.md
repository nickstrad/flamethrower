# Operating Flamethrower: binaries, configuration, routes (slices 2–7)

Verified 2026-12-23 on vm-1 by the slice harnesses `scripts/demo-s2.sh` … `demo-s7.sh`
(Opus 5.5 build, branch `opus/build`; drain, lock-loss, health and probe behaviour from
the repair round the same day). This is the contract a caller may rely on; the
design is PLAN.md.

## flamed
`flamed migrate | serve | rebuild | gc [--delete] [--wait D]`. Configuration is the
environment; secrets may come from `NAME_FILE` pointing at a 0600 file (`internal/secret`).

| Variable | Meaning |
|---|---|
| `FLAME_PG_URL` (secret), `FLAME_PG_SCHEMA` | Postgres; a schema per deployment/test run |
| `FLAME_S3_ENDPOINT`, `FLAME_S3_ADVERTISED_ENDPOINT`, `FLAME_S3_BUCKET`, `FLAME_S3_PREFIX`, `FLAME_S3_REGION` | object store; signed URLs carry the advertised endpoint |
| `FLAME_S3_ACCESS_KEY`, `FLAME_S3_SECRET_KEY` (secrets) | object store credentials |
| `FLAME_JOIN_TOKEN`, `FLAME_API_TOKEN` (secrets) | agents' and CLI's bearer tokens; empty = unauthenticated (dev only, logged) |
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
`FLAME_JAILER` (jailer path; empty = off), `FLAME_JAIL_UID`, `FLAME_JAIL_GID` (0 = 64000;
[jailer.md](jailer.md)),
`FLAME_CGROUP_ROOT` (`self` under systemd `Delegate=yes`), `FLAME_ALLOW_NO_VM=1`,
`FLAME_JOIN_TOKEN` (secret).
- Refuses to start without usable KVM and Firecracker unless `--allow-no-vm` (then it has
  no `firecracker` capability and is granted nothing).
- `FLAME_DISK_RESERVE_MIB` defaults to 2048 (PLAN.md section 4, step 3).
- Exit status 3: superseded by another process on its identity, the identity is busy
  (a stale copy of the state directory), or another agent on this host already uses the
  cgroup root of this node name (locked under `/run/lock/flamethrower-agent-cgroups/`).
  systemd must not restart it (`RestartPreventExitStatus=3`).
- SIGTERM drains: no new grants, running attempts finish (60 s), the rest are released
  (ABANDONED, not charged), then it deregisters (node `LEFT`) and exits 0.
- `flame node drain` does the same from the control plane: the next heartbeat answer
  says `draining` with `drain_ms` (time left to the node's drain deadline, 60 s after the
  call), and the agent drains until then, releases the rest, deregisters and exits 0.
  What it does depends on the state it finds, and it prints which (PLAN.md D27;
  `--json` gives `{node_id, state, drain_pending}`):
  - `ACTIVE`: `<id> was ACTIVE: draining now; …`.
  - `DRAINING` or `LEFT`: nothing to do, and it says so. Safe to repeat.
  - `LOST` (no heartbeat for the session TTL): `<id> is LOST: drain recorded and pending;
    …`. Nothing can be told to an agent that is not calling, so the drain waits on the
    node row (`drain_requested`; `flame node ls` shows `LOST (drain pending)`). When the
    agent registers again its new session starts `DRAINING`, and it drains, deregisters
    and exits 0 without being granted anything. If it never returns, the node stays
    `LOST` with the mark; `flame node evict` ends it at once (`LEFT`) and drops the mark.
  - unknown node ID: exit 1, `not_found (unknown_node)`.

  A drain outlives the session it was asked of. A node that goes `LOST` in the middle of
  its drain keeps the drain as the same mark (`LOST (drain pending)`), and an agent that
  restarts in mid-drain and takes over its `DRAINING` session before the session TTL
  starts `DRAINING` again. Either way the new session gets a whole drain deadline, is
  granted nothing, drains and deregisters. Only leaving (`LEFT`, by deregistering or by
  `flame node evict`) ends a drain; the next start after that is `ACTIVE`.
- A `Release` (the hand-back at the end of a drain) counts only while the attempt's lease
  is live on `flamed`'s clock. One that arrives after the lease expired is a loss: the
  attempt is `LOST` (`lease_expired`) and charged, whether or not the reaper got there
  first (PLAN.md D28). In `flame job history` such an attempt shows `lease_expired_at_release`.
- A failure report that arrives for an attempt already `LOST` does not change its state
  or charge it again. The attempt's reason becomes `<loss reason>; reported <reason>`,
  which is what the `REASON` column of `flame job get` prints; the reported exit code is
  kept on the attempt and is in `flame job get --json` (`attempts[].exit_code`), not in
  the table (PLAN.md D30). In `flame top` and `/metrics` such an attempt is counted once,
  as `lost`.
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
- `GET /v1/status` (API token) → snapshot for `flame top`. At most 500 live attempts and
  500 node rows (nodes with a session first, then by name); `nodes_truncated` says there
  were more, and `flame top` prints a line saying so.
- `GET /v1/gc` (API token) → what offline GC would delete (`flame gc`). The three counts
  (`losing_attempt_file_count`, `old_epoch_attempt_file_count`, `unreachable_blob_count`)
  and `bytes` (the size of everything deletable) are exact; the keys named stop at 500
  in all, with `truncated`. The two routes spell their flags differently on purpose:
  status carries two bounded lists, so its flag for the node rows is `nodes_truncated`.
  `flame gc` prints the counts and says when the listing was cut.
- `GET /v1/nodes` pages like `/v1/jobs`: `limit` (default 100, at most 500) and `after`
  (the reply's `next`), in node ID order. `flame node ls` follows the pages and sorts by
  name.
- A missing or wrong token on any route, API or join, is `401` with `kind: "auth"`,
  `code: "unauthorized"` (PLAN.md D31). `flame` prints `flame: authentication failed: …
  check FLAME_API_TOKEN` and exits 1; `flame-agent` treats it as it treats a validation
  error (it does not retry a call that cannot succeed).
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
