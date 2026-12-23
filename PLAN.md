# Flamethrower — plan (final)

Author: Fable 5.2 (planning seat). v1 written 2026-12-23; critiqued by Astra the same day;
this is the **final** revision, with Fable's disposition of every critique point in
section 12 (Nick's ruling: Fable has last say). Amended 2026-12-23 with Nick's rulings on
questions 4, 5 and 10 (section 11) and what follows from them: decisions D24 and D25,
invariant I15 and slice 9. Companion documents:
[CODING-APPROACH.md](CODING-APPROACH.md) (how code is written and tested),
[AGENTS.md](AGENTS.md) (rules for every agent working here), [STATE.md](STATE.md) (where the
project stands).

Flamethrower is a control plane that sends work to a cluster of Firecracker microVMs. Nodes
join and leave the cluster while work is running. Durable truth lives in object storage;
Postgres holds the live and cached data that object storage is bad at.

## 0. Facts this plan rests on

Checked on vm-1 on 2026-12-23 unless marked otherwise.

| Fact | Evidence |
|---|---|
| vm-1 has usable KVM. | `/dev/kvm` is readable and writable by root; CPU flags include `vmx`; `kvm_intel` nested = `Y`. Two independent boots: Firecracker v1.17.0 to a login prompt (`agent_work/scripts/kvm-smoke.sh`), and Firecracker v1.19.0 with guest kernel 6.1.155 reaching PID 1 and shutting down cleanly with exit code 0, also with no network device (lab-tools smoke test, `/root/runs/flamethrower-2026-12-22/labtools-report.md`). |
| Two Firecracker installs exist. | `/usr/local/bin/firecracker` v1.17.0 with a 4.14 guest kernel (too old: Firecracker validates 5.10, 6.1 and 6.18 only). `/opt/lab-firecracker/bin/{firecracker,jailer}` v1.19.0 with `images/x86_64/vmlinux-6.1.155`, installed by lab-tools branch `feat/firecracker-host-setup` (commits 33d9482, a5734db; reviewed by Fable 2026-12-23 and not yet merged, see section 6.1). **This plan builds on the v1.19.0 pair** (section 6.1). |
| vm-1 is small. | 4 shared vCPUs, 7 GiB RAM, 27 GiB free disk (84% used). x86_64, host kernel 6.8, cgroup v2 with `cgroup.kill`. |
| Firecracker validates 4K-page hosts only. | Its `docs/kernel-policy.md`, fetched 2026-12-23. Matters for the Pis (section 9). |
| The Firecracker Go SDK's last release is old, but the repository is alive. | Latest tag v1.0.0, 2022-08-31. `go list -m …@main` gives `v1.0.1-0.20261110195418-ef254567cf5d` (2026-11-10). The one recorded SDK-driven boot on this machine cannot be reread (its code is gone). Treated as a risk (section 6.1). |
| SeaweedFS conditional writes behave like S3's on one server. | walfleet probe, 2026-11-20 (`/root/Software/walfleet/agent_work/probes/seaweedfs-s3/RESULT.md`): `If-None-Match: *` and `If-Match` return 412 correctly, one winner in every concurrent round, with aws-sdk-go-v2. **Not tested there**, and owed by slice 2: restart after an acknowledged write, a lost response with a different winning body, paginated listing, presigned conditional PUTs. |
| Ports 5432, 8333 and 18333 on vm-1 belong to other projects. | `docker ps`. Flamethrower's compose file uses its own ports. |
| The Pi cluster cannot run Firecracker. | pi-01..pi-04 are Raspberry Pi 3 Model B Rev 1.2 (BCM2837, Cortex-A53, kernel 6.18.65, 4K pages, `/dev/kvm` present). The SoC has no ARM GIC, so KVM offers no in-kernel interrupt controller and Firecracker v1.19.0 exits with `Error creating the global interrupt controller … No such device` on all four (`/root/runs/flamethrower-2026-12-22/pi-report2.md`, 2026-12-23). No kernel or configuration change fixes that. The cluster is powered off. |
| The pinned arm64 guest boots under QEMU on vm-1. | `qemu-system-aarch64` 8.2.2 (installed 2026-12-23, decision D25). The pinned kernel and rootfs reach `flame-init` as PID 1 in about 3 s and the guest restarts cleanly (QEMU exit 0) with a PCI 16550 serial port as `ttyS0`. The kernel has no PL011 driver (`# CONFIG_SERIAL_AMBA_PL011 is not set`), so a PL011 console prints nothing. `agent_work/scripts/qemu-arm64-probe.sh`; `docs/knowledge/arm64-legs.md`. |
| The object-storage reference. | The kb has no entry titled as a book analysis. This plan uses Fable's 2026-11-15 research in `/root/Software/agentic-platforms-ideas/OBJECT-STORAGE.md` with `evidence/os-*.md`, plus the object-store and walfleet projects. If Nick meant a different document, section 11 asks. |

## 1. Scope

In scope: batch work. A unit of work is a command that runs once inside a fresh microVM with
some input files, ends, and leaves an exit code, output files and a log.

Out of scope until Nick asks for it: long-running services, guest network access, warm
starts from snapshots, workflows (jobs that depend on jobs), more than one control-plane
process, running work as a host process without a VM, and running code from people Nick
does not trust.

### The guarantee

- **At-least-once execution.** A job may run more than once (a node vanished, a lease
  expired). Work must tolerate that.
- **Exactly one committed result.** However many attempts run, a job gets one terminal
  record, and it never changes. The object store enforces this, not a clock.
- **One job per submission.** The client names the job before it first sends it. Sending
  the same submission again, any number of times, yields the same job; sending something
  different under the same name is refused.
- **No accepted job is lost.** Once submit returns, the spec is in the bucket and survives
  the loss of every process and of Postgres.
- **Progress, under stated conditions.** An accepted job becomes terminal once all of these
  hold for long enough: `flamed`, Postgres and the bucket are healthy; at least one
  `ACTIVE` node that is eligible for the job (architecture, Firecracker capability, total
  capacity) keeps claiming; faults stop. The bound is computed, not hoped for (I5). A job
  no registered node can run stays `PENDING` and says why (`no_eligible_node`); it is not
  failed, because a node may yet join.

`max_attempts` limits **dispatches that were charged**, not runs of the command: an attempt
can be charged without the command ever starting (the node died while fetching). The
result records both numbers.

## 2. Architecture

```
                 flame (CLI)
                     │ HTTP/JSON
                     ▼
   ┌──────────────────────────────┐        ┌────────────────────┐
   │ flamed  (control plane)      │───────▶│ Postgres (private) │
   │ submit · claim · heartbeat   │  pgx   │ live + cached data │
   │ decide · reaper · presign    │        └────────────────────┘
   └──────────────────────────────┘
        ▲ HTTP/JSON (agent dials)    ╲ S3 API, the only credential holder
        │                             ▼
   ┌────┴──────────────────┐        ┌────────────────────────────┐
   │ flame-agent (per node)│──────▶ │ Object store (one bucket)  │
   │ claim loop · blob     │ signed │ blobs, specs, outcomes,    │
   │ cache · VM runner     │ URLs   │ results, logs              │
   └────┬──────────────────┘        └────────────────────────────┘
        │ Firecracker
        ▼
   microVM: kernel + read-only rootfs + flame-init
            input drive (read-only) · output drive (writable) · no network
```

Four binaries, one Go module (`github.com/nickstrad/flamethrower`):

- **`flamed`** — the control plane. Holds no state of its own: everything is in the
  bucket or Postgres, so it can be killed and restarted at any point. One instance in v1.
  It is the only process with bucket credentials and the only one that reaches Postgres.
- **`flame-agent`** — one per node. Registers, pulls work, runs each attempt in a microVM,
  uploads what it produced through URLs `flamed` signs for that attempt, reports. It opens
  connections; nothing ever dials it.
- **`flame`** — the CLI: submit, cancel, list, logs, results, node list, drain, image push.
- **`flame-init`** — a small static binary that is PID 1 inside the guest. Unpacks the
  input, runs the command, packs the output, commits it, powers off.

### 2.1 What a unit of work is

A **job** is an immutable spec. The client sends the request part; `flamed` adds the rest:

```json
{
  "version": 1,
  "job_id": "0193e5a2c7b47d0e8f3a1b2c3d4e5f60",
  "request_sha256": "…",
  "accepted_at": "2026-12-23T02:10:00Z",
  "image": {"name": "alpine-base", "tag": "v1", "init_contract": 1,
            "amd64": {"kernel": "sha256:…", "rootfs": "sha256:…", "boot_args": "…"},
            "arm64": {"kernel": "sha256:…", "rootfs": "sha256:…", "boot_args": "…"}},
  "command": ["/bin/sh", "-c", "sha256sum /work/in/data.bin > /work/out/sum.txt"],
  "env": {"K": "V"},
  "inputs": [{"name": "data.bin", "digest": "sha256:…", "size": 1048576}],
  "resources": {"vcpus": 1, "mem_mib": 256, "scratch_mib": 128, "output_mib": 64,
                "log_mib": 16},
  "timeout_s": 300,
  "max_attempts": 3,
  "arch": "any",
  "requires": ["firecracker"]
}
```

- **`job_id` is the submission's identity and its idempotency key.** The client generates
  it (UUIDv7, 32 hex characters, no `-`, which SeaweedFS lists out of byte order next to
  `/`) and keeps it before the first send. `flame job submit` prints it to stderr before
  sending and accepts `--id` to resend. There is no separate idempotency key.
- **`request_sha256`** is the hash of the canonical encoding of what the client sent:
  image name and tag, command, env, inputs, resources, timeout, `max_attempts`, arch. It
  does not cover what `flamed` resolved. A resend with the same hash gets the original job
  back, with the image pinned the first time, even if the tag has moved since. A resend
  with a different hash is `409 job_id_conflict` and writes nothing.
- The image tag is resolved to digests at submit time and pinned. The job's effective
  architectures are `arch` ∩ the manifest's architectures; if that is empty, or an input
  blob is missing, or the resource rules below fail, submit is refused with 400 and nothing
  is written.
- **Everything rebuild needs is in the spec** (N2): there is no priority in v1 (the queue
  is ordered by `accepted_at`, then `job_id`), and `accepted_at` is `flamed`'s clock.
- **Resource rules checked at submit** (S4): `/work` is a tmpfs of `scratch_mib` in guest
  memory holding inputs, working files and outputs, so `sum(inputs) + output_mib ≤
  scratch_mib` and `scratch_mib + 64 ≤ mem_mib`. `output_mib` and the input drive are sized
  in whole 4 KiB blocks. `log_mib` caps the recorded console log.

An **attempt** is one dispatch of a job to one node. Its identity is an **attempt ID**: a
UUIDv7 minted by `flamed` at grant time, 32 hex characters, never reused for any job, node
or database. Every bucket path, lease, heartbeat and completion uses the attempt ID. The
ordinal ("attempt 2 of 3") is a display number kept in Postgres only.

### 2.2 Lifecycles

Job:

```
(ADMITTING) ──spec written──▶ PENDING ──claim──▶ RUNNING
                                 ▲                  │
                                 └── attempt lost / failed / abandoned, budget remains
PENDING | RUNNING ──decision recorded──▶ FINALIZING ──result.json written──▶
                                          SUCCEEDED | FAILED | CANCELLED
```

`ADMITTING` and `FINALIZING` are short internal states that mark a step in flight
(section 2.3). `SUCCEEDED`, `FAILED` and `CANCELLED` are terminal and absorbing. There is
no `CANCELLING`: a cancel is a terminal decision like any other and takes effect when it is
recorded; the VM is stopped afterwards.

Attempt:

```
LEASED ──agent reports VM started──▶ RUNNING ──▶ SUCCEEDED | FAILED | TIMED_OUT
LEASED | RUNNING ──lease or deadline expired, session ended, agent reported it stopped──▶ LOST
LEASED | RUNNING ──node drained, gave it back──▶ ABANDONED
LEASED | RUNNING ──job decided otherwise, agent confirmed the stop──▶ CANCELLED
```

Charging (D10): `FAILED`, `TIMED_OUT` and `LOST` are charged against `max_attempts`.
`ABANDONED` is not, because the node chose to hand the work back; but every dispatch counts
against `max_dispatches` (4 × `max_attempts`, configurable), so repeated drains cannot loop
forever. Reaching either limit with no success decides the job `FAILED`
(`attempts_exhausted` or `dispatch_limit`).

**Budgets are per recovery epoch** (B2). An epoch is the life of one Postgres database;
`flamed rebuild` starts a new one (section 3.2). A job that was unfinished when the
database was lost starts the new epoch with a full budget. The alternative, a durable grant
ledger in the bucket, would put a bucket write on every claim to protect a limit whose only
job is to stop infinite loops, across an event that needs an operator. Attempts from an
earlier epoch are dead: their agents are fenced, their completions are refused, and their
files are debris for GC.

### 2.3 The commit rule: intent in Postgres, commit in the bucket, confirm in Postgres

Three steps, the same for every durable fact:

1. **Intent.** One short transaction records what is about to be published and locks out
   competitors. Nothing is true yet and nothing is acknowledged.
2. **Commit.** One conditional bucket write (`If-None-Match: *`). This write, and only
   this write, makes the fact true. It survives everything.
3. **Confirm.** One short transaction copies the fact into the rows, then the caller is
   answered.

The intent exists so that an interrupted step is found by a query, not by listing the
bucket, and so that competing deciders are ordered by a row lock before anything
irreversible happens. If Postgres is lost between steps, the bucket is right and the lost
intent was never acknowledged. No transaction ever contains a bucket call.

| Fact | Intent (who) | Commit object | Confirm | Swept when interrupted |
|---|---|---|---|---|
| Job accepted | `jobs` row `ADMITTING` with the request hash (`flamed`) | `jobs/<id>/spec.json` | row → `PENDING`, then 200 | reaper: `ADMITTING` older than its deadline → check the bucket; spec exists → `PENDING`, else delete the row |
| Attempt finished | the attempt row and its lease (`flamed`, at grant) | `attempts/<attempt_id>/outcome.json` (agent, through a signed URL) | `Complete`, or the outcome check below | before an attempt is declared `LOST` and before a job is failed for it, `flamed` reads its `outcome.json` |
| Job terminal | `jobs.decision` = the exact result bytes, state `FINALIZING` (`flamed`) | `jobs/<id>/result.json` | row → terminal state, attempts closed | reaper and startup: every `FINALIZING` row publishes its stored bytes again |

**A job is terminal if and only if `result.json` exists.** Failure and cancellation write
it too. Postgres only repeats what the bucket says.

#### Deciding a terminal state (B3)

Every terminal proposal — success, final failure, final expiry, cancel — goes through one
function, `Decide(job, proposal)`, and nothing else writes `result.json`:

1. Transaction, job row locked `FOR UPDATE`. If the job is terminal, return its result. If
   a decision is already stored, use it and discard the proposal. Otherwise check the
   proposal is **eligible right now**, against the locked rows and the clock passed in; if
   so store the decision (the canonical result bytes), set `FINALIZING`, mark every other
   live attempt `stop_requested`, commit. If not eligible, return the reason.
2. Write `result.json` create-if-absent with the stored bytes. On 412, read the object:
   same bytes → continue; different bytes → the bucket wins, the stored decision is
   replaced by what was read, and the event is logged as `result_conflict` (it can only
   follow a lost database).
3. Transaction: the row takes the terminal state the bucket holds.

The caller of `Decide`, whoever it is, is answered with the result that was published,
which may not be the one it proposed. That is what "the loser reads back" means.

Eligibility, checked in step 1:

| Proposal | Eligible when |
|---|---|
| **Success** by attempt A | A has a row in this database (it was granted by `flamed` in this epoch); A is `LEASED`, `RUNNING` or `LOST`; A's `outcome.json` exists, names this job, attempt, node and session, and says success with a verified commit record (section 4). `ABANDONED` and `CANCELLED` attempts, attempts with no row, and attempts from an earlier epoch can never win. |
| **Failure** | An attempt was just charged (its failure outcome was read, or it was declared `LOST` after its outcome was checked and found absent or not a success), and the budget is now spent. Otherwise the job returns to `PENDING`. |
| **Cancel** | Always, while the job is undecided. Acknowledged to the caller only after step 2. A cancel that finds the job decided returns that result. |
| **Unrunnable** | Not a proposal: unrunnable specs are refused at submit. |

Expiry and renewal cannot cross (the race in v1): declaring an attempt `LOST` is `UPDATE …
WHERE state IN (LEASED, RUNNING) AND lease_expires_at <= $now`, and renewing it is `UPDATE …
WHERE state IN (LEASED, RUNNING) AND lease_expires_at > $now AND session_id = $sid`. Both
take the attempt's row lock, so exactly one matches. An expired lease is never renewed, even
if the reaper has not run yet; a renewed lease is never declared lost. The failure decision
is stored in Postgres, under the job lock, before any bucket write.

**Late success** (D11). A `LOST` attempt whose node did finish may still win while the job
is undecided: the first eligible success to reach `Decide` wins, and the replacement
attempt is told to stop. The agent repeats `Complete` with the attempt ID until it gets a
definite answer. A late failure changes nothing; that attempt was already charged. An
outcome that lands after `flamed` checked for it, for an attempt already expired, depends
on that `Complete`; if the job was decided in between, the answer is the published result.

**Cancel versus late success.** Whichever stores its decision first wins. Cancel takes
effect at step 1; from then on no success is eligible. The VM is stopped through the next
heartbeat reply and its reservation is held until the agent confirms the stop or the lease
runs out.

#### What the object store may answer (S9)

Handled in one place, `internal/objstore`. ETags are opaque tokens, never parsed or hashed.

| Operation | 200 | 412 (or 409 from a store that uses it) | 404 |
|---|---|---|---|
| Create spec | accepted | read it; compare `request_sha256`: equal → same job; different → `job_id_conflict` | — |
| Create result | published | read it; compare bytes (above) | — |
| Create outcome, output, log segment (agent) | done | `HEAD`; same size → done (a retry of its own write); different → attempt fails `artifact_conflict` | — |
| Replace image tag (`If-Match`) | moved | re-read; if it now equals what was sent → done; else `tag_moved` to the caller | create-if-absent path |
| Read | value | — | not found (after a 200 create this is a store fault: stop and alarm) |

A conditional write whose response was lost and which was retried returns 412 to the writer
that won, so a 412 never means "I lost" until the object has been read. One retry owner:
the AWS SDK's retryer is switched off in the adapter, and the adapter's own bounded backoff
runs inside the caller's deadline. Blobs are content-addressed and written without a
condition (the same key is the same bytes). v1 uses single-part PUTs only (blobs up to
4 GiB); multipart, and its conditional completion, is not used and not claimed.

### 2.4 Membership: joining, leaving, vanishing

Membership is live data with a heartbeat every two seconds. That is the wrong shape for an
object store, so it lives in Postgres.

**Identities** (B4).

- **Node ID**: a UUID the agent generates once and keeps in its state directory. The node
  name is a label. The state directory is held with an exclusive `flock` for the agent's
  life, so one host cannot run two agents on one identity.
- **Session ID**: a random 128-bit value the agent generates at every process start. All
  agent calls carry `(node_id, session_id)`. Sessions are never numbered, so a fresh
  database cannot produce one that matches a session from before a rebuild.

**Calls.**

- **Register** `(node_id, session_id, name, arch, capacity, capabilities, firecracker
  version, join token, supersedes?)`. Idempotent: repeating it for the node's current
  session returns the same answer. For a node with a *different* live session it is
  refused (`409 node_busy`) unless `supersedes` names that live session's ID. The agent
  keeps its last session ID in the state directory, so a restarted agent can take over at
  once, and only it can. The superseded session's attempts go through the loss path below.
- **Heartbeat** `(session, seq, holding[], started[], stopped[], free)` every 2 s. `seq`
  rises by one per beat; a beat whose `seq` is not above the last one accepted changes
  nothing. `holding` names every attempt the agent holds, from the moment it has the grant
  until it has an answer to `Complete`. **A lease is renewed only by being named**, only
  if it belongs to this session, is live and has not expired, and never past the attempt's
  deadline. `stopped` names attempts the agent killed on its own (self-fence, local
  deadline, runner failure) with the reason; they become `LOST` at once, with the outcome
  check (or `CANCELLED`, if a stop had been requested). The reply lists attempts to stop (expired, unknown, `stop_requested`, decided) and
  the lease length as a duration, never as a wall-clock time.
- **Claim** `(session, claim_id, free)`. Long-poll. One short transaction: lock the node
  row; require the session to be current and the node `ACTIVE`; compute what is free as
  capacity minus the reservations of the node's live attempts, capped by the `free` the
  agent reported (a ceiling, never a floor); walk the pending jobs this node is eligible
  for, oldest first, granting each that fits and **stopping at the first that does not**
  (so a stream of small jobs cannot starve a large one on this node; jobs larger than the
  node's total capacity are skipped); insert the attempt rows. Repeating a `claim_id`
  returns the same grants, so a lost reply loses nothing; an agent sends a new `claim_id`
  only after the previous one was answered. A grant nobody names in a heartbeat simply
  expires.
- **Complete** `(attempt_id)` and **Release** `(attempt_id)`: idempotent by attempt ID.
- **Deregister** `(session)`: `DRAINING` → `LEFT`.

**Fencing.** A call from a session that is not the node's current one is answered `409
fenced` with a reason, and changes nothing (except an eligible late `Complete`):

- `expired` or `unknown_session` (cut off past the TTL, or the database was rebuilt): the
  agent kills its VMs and registers a new session. Nothing is live to collide with.
- `superseded` (another process took over this node ID): the agent kills its VMs and
  **exits non-zero**. It does not register again, so two agents with one identity cannot
  fence each other in a loop. `flame node evict` is the operator's override.

**Leases and deadlines** (S2). Node health and attempt progress are separate:

- Each grant has its own lease (10 s), renewed by naming it. A healthy node that stops
  naming a wedged attempt lets that one lapse.
- Each grant has a hard **attempt deadline** fixed at grant time: stage budget + the
  job's `timeout_s` + collect budget. Renewal never passes it. An agent whose fetch or
  upload hangs forever therefore loses the attempt even while its heartbeats are healthy.
- The agent enforces the same three phases locally with its monotonic timer (stage, run,
  collect) and reports the attempt as an outcome (`TIMED_OUT` for the run phase) or in
  `stopped`. The server's clock alone decides whether a grant is still eligible.
- Uploading never blocks heartbeats or killing a VM: they run on separate, bounded
  goroutines.

**Leaving and vanishing.**

- **Drain.** SIGTERM or `flame node drain` moves the node to `DRAINING` under the node row
  lock (the same lock Claim takes): no new grants; running attempts get until the drain
  deadline; any still running are killed and handed back with `Release` (`ABANDONED`).
- **Vanish.** No accepted heartbeat for the session TTL (10 s): the reaper ends the
  session, marks the node `LOST`, and its attempts go through the loss path.
- **The loss path**, for every attempt that expires, is superseded or is reported
  stopped: guarded transition to `LOST` (frees the reservation) → read its `outcome.json`
  → success: `Decide`; otherwise charge it and return the job to `PENDING` or `Decide`
  failure. A job found `RUNNING` with no live attempt is resumed at the read.
- **Self-fencing.** An agent with no heartbeat accepted for 8 s, measured from when it sent
  the last accepted one, kills its VMs. This only shortens overlap; correctness never
  depends on it.

**Owning the VMM** (S3). From slice 1, not slice 8:

- Each attempt gets its own cgroup (v2), created before the VMM is started, and the VMM is
  born inside it (`clone3` into the cgroup). There is no moment at which a child exists
  that the agent has not durably recorded: the cgroup directory is the record.
- The VMM is started with a parent-death signal (`SIGKILL`), from a thread locked for the
  agent's life, so killing the agent kills its VMs even if the agent never comes back.
- A starting agent, before it registers: takes the state-directory lock, then for every
  leftover attempt cgroup kills it with `cgroup.kill`, **waits until `cgroup.events` says
  `populated 0`** (an empty `cgroup.procs` is not enough: a dying VMM leaves it before its
  threads have exited), removes the cgroup, retrying `EBUSY` within a 30 s bound and
  failing the start if it is still busy, then removes the attempt directory. Only then does it report capacity. Killing is by
  cgroup membership, never by name or pattern.
- A running agent removes an attempt directory only after `Complete` was answered or the
  attempt was stopped. A restart abandons what it finds; those attempts are lost.
- An agent that dies and stays down leaves no attempt state either (SOL-1; fix approved by
  Nick, 2026-12-23). Each attempt has a guard: a tiny process started with the attempt,
  outside its cgroup, holding the read end of a pipe only the agent can write. On every
  path the agent lives through it removes the attempt's directory (and the launcher the
  cgroup) itself, then stands the guard down. If the agent dies first, the guard reads EOF,
  kills the attempt cgroup, retries `rmdir` (re-arming `cgroup.kill`, with backoff) until
  the cgroup is gone, within 30 s, and removes the attempt directory; a cgroup it cannot
  remove in that time is reported on the agent's stderr and the guard exits 1. It acts only on its own attempt's paths (attempt IDs are never
  reused) and only after its owner is dead, so it cannot race live work, and it tolerates a
  restarted agent sweeping the same paths. Under the systemd unit (`KillMode=mixed`) the
  final kill of the unit's cgroup may take the guard too; the restart then sweeps.
- On a shared host, every VMM launch (agents, tests, demos, any worktree) first takes one
  of four `flock` slot files under `/run/lock/flamethrower-vm-slots/` and passes the locked
  descriptor to the VMM, so the slot stays taken while an orphan lives. This is how the
  four-VM ceiling on vm-1 holds across worktrees.

Only `flamed`'s clock decides expiry. It is passed into every query as a parameter (no
`now()` in SQL), so tests set the time and a second `flamed` could later share one source.

Defaults (all configurable): heartbeat 2 s, lease 10 s, self-fence 8 s, session TTL 10 s,
reaper tick 1 s, claim long-poll 20 s, drain deadline 60 s, stage budget 120 s, collect
budget 120 s, signed-URL lifetime 15 min.

### 2.5 The wire contract (S13)

HTTP/JSON on `net/http`, every route under `/v1/`. Request and response bodies are
dedicated DTO types in `internal/httpapi`, never domain structs, with unknown fields
rejected. Errors have one shape: `{"error": {"kind": "validation|conflict|not_found|
overload|infrastructure", "code": "job_id_conflict", "message": "…", "retryable": false}}`.

| Route | Replay rule |
|---|---|
| `PUT /v1/jobs/{job_id}` | Same request hash → same 200 body. Different → 409. |
| `POST /v1/jobs/{job_id}/cancel` | Returns the published result, whatever it is. |
| `GET /v1/jobs`, `/v1/jobs/{id}`, `/v1/jobs/{id}/events`, `/v1/jobs/{id}/result`, `/v1/nodes`, `/v1/status` | Read-only; lists paginate. `result` carries signed GET URLs. `status` is the control snapshot and node rows behind `flame top`, listing at most 500 live attempts. |
| `POST /v1/blobs/uploads` | Returns signed PUT URLs for named digests not yet stored, and a signed GET for each one stored (`flame preflight --remote` reads its probe back with it); repeatable. |
| `PUT /v1/images/{name}/tags/{tag}` | Body says what the tag is expected to be now (absent, or a manifest digest); repeatable. |
| `PUT /v1/nodes/{node_id}/sessions/{session_id}` | Register; same session → same answer. |
| `POST /v1/sessions/{session_id}/heartbeats` | `seq` not above the last accepted → no change. |
| `PUT /v1/sessions/{session_id}/claims/{claim_id}` | Same `claim_id` → same grants. |
| `POST /v1/attempts/{attempt_id}/uploads` | Signed URLs under that attempt's prefix only; repeatable. |
| `POST /v1/attempts/{attempt_id}/complete`, `/release` | Idempotent by attempt ID. |
| `DELETE /v1/sessions/{session_id}`, `POST /v1/nodes/{node_id}/drain`, `/evict` | Idempotent. |

## 3. Storage split

### 3.1 Object storage — the durable record

One bucket (SeaweedFS grows volumes per bucket; the walfleet probe hit that limit at three
buckets), with a configurable root prefix so tests and demos are isolated. Every object is
immutable except image tags.

```
blobs/sha256/<aa>/<64-hex>                  content-addressed: kernels, rootfs images, job
                                            input files. <aa> = first two hex.
images/<name>/<tag>.json                    image manifest: per-arch kernel and rootfs
                                            digests, boot args, init contract version.
                                            The one mutable kind: replaced with If-Match.
jobs/<job_id>/spec.json                     the job as accepted. Create-if-absent. flamed.
jobs/<job_id>/result.json                   the terminal record: state, reason, winning
                                            attempt ID, exit code, charged attempts,
                                            executions, decided_at, epoch. Create-if-absent.
                                            flamed. Exists ⇔ terminal.
jobs/<job_id>/attempts/<attempt_id>/outcome.json   what the attempt did: job, attempt,
                                            node, session, state, reason, exit code,
                                            timings, output digest and length, file list,
                                            log segment count, bytes, truncation.
                                            Create-if-absent. Agent, signed URL.
jobs/<job_id>/attempts/<attempt_id>/output.tar     the verified output payload, byte for
                                            byte as the guest committed it. One object.
jobs/<job_id>/attempts/<attempt_id>/log/<seq>.log  console log segments, numbered from
                                            000001, each written once.
epochs/<epoch_id>.json                      one per database life: when it started and why.
```

Why one `output.tar` per attempt instead of a file tree: one write commits the whole
output, its digest is the one in the guest's commit record, and a reader checks every
winning byte with one hash. `flame job result --extract` unpacks it with the same reader
and the same path rules the agent used.

**Who may write what** (S8). Only `flamed` holds bucket credentials. Agents and the CLI get
short-lived signed URLs from `flamed`, each for one key and one method: agents for PUTs
under their own attempt prefix (with `If-None-Match: *` signed in) and GETs of the blobs
their grant names; the CLI for blob PUTs and result GETs. So an ordinary client cannot
overwrite or delete a spec, a result or another attempt's files, from the first
distributed slice. URLs are signed against the **advertised** S3 endpoint (the address
nodes use), which is configured separately from the endpoint `flamed` itself dials. If the
slice 2 contract suite shows the store does not honour signed conditional PUTs, the
fallback is per-identity prefix policies in the store, and Nick is told.

### 3.2 Postgres — live and cached data

Only `flamed` talks to Postgres. It is not reachable from nodes.

| Table | What it is for | If lost |
|---|---|---|
| `meta` | The epoch ID of this database. | A new epoch begins. |
| `nodes`, `sessions` | Membership: node ID, name, arch, capabilities, capacity, state (`ACTIVE`/`DRAINING`/`LOST`/`LEFT`), current session, last accepted `seq`, `last_heartbeat_at`. | Nodes register again. |
| `jobs` | The queue and index: state, request hash, effective archs, resources, charged and dispatched counts, limits, `accepted_at`, the stored `decision`, winning attempt. A cache of `spec.json` and `result.json` plus the live state between them. | Rebuilt from the bucket. |
| `attempts` | One row per grant: attempt ID, job, ordinal, node, session, `claim_id`, state, reservation, `lease_expires_at`, `deadline_at`, `stop_requested`, whether the command started, exit code, reason. The lease lives here. | Forgotten. Their jobs rerun in the new epoch. |
| `job_events` | Append-only record of every transition (who, when, from, to, why). Feeds `flame job history`, harness timelines and test oracles. Bounded retention: the reaper deletes a job's events 7 days after it is terminal (`FLAME_EVENTS_RETENTION`) and keeps only the first and last 200 of any job, in bounded batches. | Lost; it is a debugging aid. |
| `goose_db_version` | Migration bookkeeping. | Recreated by migrating. |

**What rebuild reproduces** (slice 7, I10), exactly: for every spec, the job's ID, request
hash, `accepted_at` and spec-derived columns; for every job with a `result.json`, its
terminal state, reason, winning attempt ID, exit code and `decided_at`. Every other job is
`PENDING` with zero counts. **What it does not reproduce, by design:** nodes and sessions,
live attempts, rows of attempts that did not win, charged and dispatched counts,
`job_events`. Rebuilding twice gives the same rows as rebuilding once.

## 4. Firecracker lifecycle per attempt

1. **Claim.** The agent receives the spec, the attempt ID, its deadline budget and signed
   URLs for the blobs of its architecture.
2. **Fetch.** Kernel, rootfs and inputs go into a local cache keyed by digest, verified by
   SHA-256 on download. Fetches of one digest are coalesced. A fetch reserves its size in
   the cache before it starts; entries are pinned while any attempt is staging or running
   on them and are never evicted while pinned; the cap is never exceeded, and a fetch that
   cannot reserve waits inside the stage budget.
3. **Stage.** A per-attempt directory holds the **input drive**, the **output drive** (a
   sparse file of `output_mib` + one block), the console log spool and the launcher's
   files (a config file for the config-file launcher; an API socket only if the SDK
   launcher is the one in use). The agent claims nothing while free disk under its state
   directory is below a reserve (default 2 GiB) plus the full, non-sparse size of every
   staged drive and log cap.
4. **Boot.** Firecracker starts inside the attempt's cgroup with the kernel, the rootfs
   attached **read-only** and shared by every VM using that image, the two drives,
   `vcpus`, `mem_mib`, and `init=/sbin/flame-init`. No network device is configured, and
   the runner contract suite asserts the guest sees none.
5. **Run.** `flame-init` mounts `/proc`, `/sys`, `/dev` and a tmpfs of `scratch_mib` at
   `/work`, verifies and unpacks the input drive into `/work/in`, runs the command with
   output on `/dev/console`, reaps every child as PID 1, and when the command exits kills
   whatever processes remain before it reads `/work/out`.
6. **Commit.** `flame-init` writes the output payload, flushes it, then writes and flushes
   the commit record, then powers off (details below).
7. **Watch.** The agent drains the console continuously. It records up to `log_mib`, in
   segments spooled to local disk and uploaded as they fill; past the cap it keeps draining
   but stops recording, and the outcome says `log_truncated` with the number of bytes
   dropped. A store outage therefore costs at most `log_mib` of disk per attempt and never
   blocks the guest. The agent kills the VM (through its cgroup) on timeout, on a stop
   request, or on self-fence.
8. **Collect.** The agent verifies the commit record and the whole payload, uploads
   `output.tar`, the last log segments, then `outcome.json`, then calls `Complete`.
9. **Clean.** The attempt directory and cgroup are removed after `Complete` is answered or
   the attempt is stopped.

### 4.1 The drive format (B6)

Both drives are raw block devices with the same layout; no filesystem, no `mkfs`, no
mounts, identical pure-Go code on x86 and ARM and inside the guest (`internal/guestio`).

```
block 0 (4096 bytes)   commit record: magic, format version, attempt ID, flags,
                       exit code, payload length, payload SHA-256, entry count,
                       SHA-256 of the record itself. All-zero = never committed.
block 1 …              payload: one tar stream, zero-padded to a whole block.
```

- **The writer commits last.** Payload first, flush, then block 0, flush. A fresh sparse
  drive reads as zeros, so a guest that died at any earlier point leaves an all-zero
  block 0, which means "not committed", whatever the payload area holds.
- **The reader trusts nothing before it verifies.** Block 0 must parse, carry the expected
  attempt ID, and declare a length that fits the device; the whole declared payload must
  hash to the declared digest; the tar must then parse to exactly the declared entry count
  within the limits. Only then is anything published or unpacked.
- **Tar rules, on both read paths** (the guest reading inputs, the host and CLI reading
  outputs): regular files and directories only; no links, devices, FIFOs or other special
  entries; relative paths with no `..` and no empty or reserved names; no duplicates;
  limits on path length, entry count and total expanded bytes, all enforced before a byte
  is extracted.
- **The exit code lives in the commit record**, not in the payload. A valid empty output is
  a committed record over an empty tar stream. If `/work/out` does not fit, the guest
  commits a record with the `overflow` flag and no payload.

How the agent classifies an attempt, in this order of precedence:

| # | What happened | Attempt state, reason |
|---|---|---|
| 1 | The agent killed the VM for a stop request or self-fence | no outcome; reported `stopped` |
| 2 | The agent killed the VM at the run deadline | `TIMED_OUT` (even if a commit record is present) |
| 3 | Stage or collect budget ran out, or a blob failed its digest | `FAILED` `stage_timeout` / `collect_timeout` / `blob_corrupt` |
| 4 | The VM exited; block 0 is all zero | `FAILED` `guest_crashed` (covers guest OOM: the kernel panics and the VM exits) |
| 5 | Block 0 or the payload fails any check above | `FAILED` `output_invalid` |
| 6 | Valid record with the `overflow` flag | `FAILED` `output_too_large` |
| 7 | Valid record, exit code ≠ 0 | `FAILED` `exit_nonzero`; the output is still uploaded |
| 8 | Valid record, exit code 0 | `SUCCEEDED` |

**The jailer** (chroot, dropped privileges, seccomp) arrives in slice 8. Until then
Firecracker runs as a child of the agent, in its own cgroup, and the cluster runs only
Nick's own work.

### 4.2 Networking assumptions (all of them)

1. The agent and the CLI reach `flamed` at its **advertised URL**. `flamed` has a listen
   address and an advertised URL, configured separately; it binds the interface named, not
   every interface. For the Pis the advertised URL is vm-1's tailnet address.
2. The agent and the CLI reach the object store at its **advertised S3 endpoint**, with
   signed URLs only. A Compose service name or a loopback address is not an advertised
   endpoint; `flame preflight --remote`, run on the node as the service user, checks both
   addresses, DNS and a signed round trip before an agent is started there.
3. Only `flamed` reaches Postgres. Postgres listens on loopback or the Compose network.
4. Nodes accept no inbound connections.
5. Guests have no network. Data goes in and out on block devices; logs go out on the
   console.
6. No TLS inside the tailnet in v1 (WireGuard already encrypts it). Agents present a shared
   join token; the CLI presents an API token. The tailnet provides reachability, not
   authority: authority over bucket keys comes from the signed URLs (section 3.1).

## 5. Libraries

Nick's direction: lean on proven libraries. Service SDKs and drivers sit behind an
interface the project owns, in one adapter package each, so the core can be tested without
them. Small utilities (`errgroup`, `backoff`, `uuid`) are used directly where the table
allows and get no interface and no fake.

| Need | Library | Where it is allowed |
|---|---|---|
| Postgres | `github.com/jackc/pgx/v5` (+ `pgxpool`), v5.13 | `internal/pgstore` |
| SQL → Go | `sqlc`, version pinned in the `Makefile`; generated code is committed and the gate regenerates it and fails on any difference | generates into `internal/pgstore` |
| Migrations | `github.com/pressly/goose/v3`, embedded SQL files, over `pgx/v5/stdlib` (goose needs a `database/sql` handle) | `internal/pgstore` |
| Object store | `github.com/aws/aws-sdk-go-v2` modules: `aws`, `config`, `credentials`, `service/s3` (typed `IfNoneMatch`/`IfMatch`, presigning), and `github.com/aws/smithy-go` for error codes | `internal/objstore` |
| Firecracker | `github.com/firecracker-microvm/firecracker-go-sdk`, only if it wins the slice 0 qualification (section 6.1) | `internal/vmm/firecracker` |
| Property tests | `pgregory.net/rapid` v1.3.0 | `*_test.go`, and test-helper packages named `*test` (`objstoretest`, `runnertest`, `vmmtest`) that no binary links (enforced by `check-imports.sh`) |
| Test diffs | `github.com/google/go-cmp` | `*_test.go` only |
| CLI | `github.com/spf13/cobra` | `internal/cli`, `cmd/` |
| SDK logger | `github.com/sirupsen/logrus` v1.8.1, only because the Firecracker SDK's `WithLogger` takes a logrus entry (added in the repair round, 2026-12-23) | `internal/vmm/firecracker` (the SDK launcher only) |
| IDs | `github.com/google/uuid` (UUIDv7) | `internal/domain` (the one exception to stdlib-only there) |
| Concurrency | `golang.org/x/sync` (`errgroup`, `semaphore`, `singleflight`) | anywhere outside `internal/domain` |
| Linux syscalls | `golang.org/x/sys/unix` (cgroup descriptor, `flock`, `reboot`) | `internal/vmm`, `internal/agent`, `cmd/flame-init`, in `_linux.go` files |
| Retry | `github.com/cenkalti/backoff/v5` | adapters and `internal/agent` |
| Logs | `log/slog` (standard library) | everywhere, injected |
| HTTP | `net/http` (standard library, Go 1.22 route patterns) | `internal/httpapi` |
| Telemetry | The OpenTelemetry Go SDK (`go.opentelemetry.io/otel`, `otel/metric`, `otel/sdk/metric`, v1.48.0) and its Prometheus exporter (`go.opentelemetry.io/otel/exporters/prometheus` v0.70.0, over `github.com/prometheus/client_golang` v1.25.0 for the registry and the `/metrics` handler). All Apache-2.0; released 2026-12-03 (client_golang 2026-10-08) and actively developed (134 and 80 open issues on 2026-12-23) | `internal/telemetry` and `cmd/` (enforced by `check-imports.sh`) |

Local services, by Docker Compose: `postgres:17` and `chrislusf/seaweedfs:4.48`, the images
already in use on vm-1, on Flamethrower's own ports, SeaweedFS on a persistent volume.

Platform rules: `flame` builds for linux/amd64, linux/arm64 and darwin/arm64; `preflight`
and `run-local` are Linux-only and live in `_linux.go` files with a stub elsewhere.
`flame-init` imports the standard library, `x/sys` and `internal/guestio` only; the
import check enforces it.

Deliberately not used: an ORM; a message broker (Postgres is the queue); a gossip or
consensus library (Postgres is the membership table); gRPC (D6); testcontainers (Compose
plus environment-gated tests is the house pattern).

## 6. Risks

### 6.1 Which launcher drives Firecracker

One version pair: **Firecracker and jailer v1.19.0**, guest kernel **6.1.155** from the
Firecracker CI bucket, pinned by SHA-256 for both architectures in `images/pins.env`
(the same pins as lab-tools `firecracker/fc-common.sh`). On vm-1 the install at
`/opt/lab-firecracker` is used by explicit path, read-only, and `flame preflight` checks
every file's digest. That install comes from a lab-tools branch. Fable's review
(2026-12-23) did not pass the branch: a failed smoke-rootfs build is recorded as done, and
its README is wrong about these Pis. Neither finding touches what Flamethrower uses, which
is the two release binaries, taken from a tarball checked against the published SHA-256 and
checked again by digest at every preflight. So the install stays in use as it is and slice 0
does not install its own copy.

Two launchers behind one `vmm.Runner` interface are qualified in slice 0, **on the job
path, not on a hello boot**: read-only rootfs, two extra drives, console capture, kill on
cancel, kill on timeout, clean guest power-off with exit code 0, no network device, launch
as the service user inside a cgroup.

- **Config-file launcher**: writes a JSON config and starts `firecracker --no-api
  --config-file`. No SDK, no API socket. Proven by hand twice on this host.
- **SDK launcher**: the Go SDK at its v1.0.0 tag; if that fails, at the pinned revision
  `ef254567cf5d` from upstream main.

Rule: the SDK is used if a pinned version passes every row, because Nick named it.
Otherwise the config-file launcher is the implementation and Nick is told (question 8). A
bespoke API-socket client is not written in either case. The table of results goes in
`docs/knowledge/`. The same qualification runs on a Pi before the ARM verdict (section 9).

### 6.2 A host without KVM

There is no host-process fallback (S5). A command run in a temporary directory on the host
has neither the image's filesystem nor any isolation, so it is not the same job.

- `flame-agent` checks KVM and Firecracker at start. Without them it refuses to start,
  unless `--allow-no-vm`, in which case it registers with no `firecracker` capability.
- Every v1 job requires `firecracker`. A node without the capability is never granted one;
  the job stays `PENDING` with `no_eligible_node`.
- Control-plane tests that need thousands of attempts use a **scripted runner**
  (`internal/vmm/vmmtest`): a test-only `vmm.Runner` that plays back fixtures (run for
  this long, then this commit record and console output). It is not linked into any
  binary. It passes the same runner contract suite as the Firecracker runner.
- Nick ruled on 2026-12-22 (question 10): a node without KVM never runs work as a host
  process. This is a Firecracker platform and KVM is assumed. Host execution is not a
  later option to plan for.

If vm-1 ever loses KVM, slices that boot VMs move to another KVM host; nothing else waits.
`/dev/kvm` can look absent inside a sandbox when the host has it: check from the context
that will launch the VM.

### 6.3 Others

- **vm-1 capacity.** Four shared vCPUs, 27 GiB free. Demos use small single-vCPU guests
  and at most four at once, enforced by the slot locks (section 2.4). Real-VM tests are
  serialized host-wide.
- **Duplicate execution surprises a user.** Stated in the guarantee, in `flame job submit`
  help, and visible in `flame job history`.
- **Head-of-line placement costs utilization.** A node waits for room for its oldest
  eligible job rather than filling up with younger small ones. Accepted for v1: it is what
  makes the progress guarantee true. Smarter packing is a later change to one query.
- **Only SeaweedFS 4.48 is claimed.** Conditional-write behaviour differs by store (Azure
  answers 409, GCS ignores `If-Match`). Any other store must pass the slice 2 contract
  suite before the plan says it works.
- **Signed URLs are bearer tokens** for 15 minutes for one key. Fine on a private tailnet
  with only Nick's work.
- **A blob with wrong bytes is found late**, by the agent's digest check, and costs the
  job its attempts. Acceptable while only Nick uploads.

## 7. Testing approach

Property-driven development with `pgregory.net/rapid`. **No deterministic simulation
testing**: no simulated network, no virtual scheduler, no simulation engine. Tests drive
the real code through its real interfaces. Nick allowed one exception on 2026-12-22: Fable
may add simulation for power-loss and crash-timing tests where it judges simulation the
right tool. Fable has not used it; the reasons are under "Power loss" below (D24).

Five layers, each written before or with the code it pins:

1. **Pure properties** on `internal/domain` and `internal/guestio`: round trips, state
   machine laws, decoders.
2. **Stateful model properties** (`rapid` state machines): a short, obviously correct
   in-memory model next to the real component. Rapid generates action sequences, one
   action at a time; after every action the real component and the model must agree and
   every safety invariant must hold. The real component is the real code against **real
   Postgres** and either the in-memory object store or SeaweedFS. The only injected thing
   is the clock.
3. **Concurrent families** (S11). A sequential history cannot show an overwritten winner
   or an overcommit between two steps. So: rapid generates a small family (two to four) of
   calls with distinct IDs, issued **at the same time** by real clients against the real
   server and real Postgres, with barriers at named I/O boundaries (before and after a
   bucket write, before a transaction commits) supplied by the fault-injecting wrappers.
   The test records every reply and what became durable, including the result object's
   bytes read several times across retries, and passes only if **some** sequential order
   of those calls, run on the model, explains all of it. Barriers hold real goroutines at
   real I/O; nothing owns the scheduler. The critical families are rerun on SeaweedFS.
4. **Kill-point tests** (B5). The real binaries are started with `FLAME_CRASH_AT=<point>`,
   which makes the process exit at a named point (`internal/crashpoint`, a no-op unless
   the variable is set at start). Points sit immediately after each durable write and
   before its paired write or call, in `flamed` and in the agent. After the crash the
   processes are restarted and must converge to a correct state **with no new user
   request**.
5. **Contract suites**: one set of tests run against every implementation of an interface
   (in-memory and S3 object stores; scripted and Firecracker runners; model store and
   Postgres), so the fakes used above are known to behave like the real things.

On top, each slice ships a **harness**: a `make demo-sN` target that runs the real binaries
and prints what happened, ending in a verdict computed from the bucket and the database
by the oracle the slice names. A verdict is `PASS`, `FAIL` or `PENDING`; a harness with a
hardware leg that did not run prints `VERDICT: PENDING (<leg>)` for that leg and never
`PASS` (S12).

Safety is checked at every step; a stable projection is compared only after repair has
finished. Test budgets are separate: `make test` (no services, seconds), `make test-prop`
(2,000 rapid checks, pure and model properties), `make test-int` (Postgres and SeaweedFS,
each run in its own schema and bucket prefix), `make test-vm` (boots VMs; small case
counts; takes the host-wide slot locks).

The invariants, named once and referenced by slice:

| # | Invariant |
|---|---|
| I1 | Job and attempt states only move along the edges in section 2.2; terminal states never change. |
| I2 | A job has at most one live attempt (`LEASED` or `RUNNING`) in Postgres. |
| I3 | An attempt ID is never issued twice, for any job, node or epoch. Within one epoch, charged attempts ≤ `max_attempts` and dispatches ≤ `max_dispatches`. |
| I4 | A job has at most one `result.json` and its bytes never change. The row is terminal only if it exists and agrees. A result naming a winner names an attempt granted by `flamed`, whose `outcome.json` exists, says success and matches the result. |
| I5 | Take a finite backlog. Once faults stop, with `flamed`, Postgres and the bucket healthy and at least one eligible `ACTIVE` node claiming, every job that has an eligible node becomes terminal within a bound computed from the backlog, the retry limits, the reaper tick and the attempt deadlines. A job with no eligible node stays `PENDING` and reports `no_eligible_node`. |
| I6 | A grant goes only to the current session of a node that is `ACTIVE` at grant time, of an eligible architecture, with the required capability. At every commit, the reservations of a node's live attempts sum to no more than its capacity. |
| I7 | A call from a stale or unknown session, a heartbeat with an old `seq`, or a call naming an unknown attempt changes nothing; the one exception is an eligible late success (section 2.3). An expired lease is never renewed. |
| I8 | Every mutating call is idempotent under replay, duplication and reordering by its ID (job, session, `seq`, claim, attempt). Checked by counting specs, results, attempt rows and command executions, not only rows. |
| I9 | Every decoder (spec, outcome, result, keys, commit record, tar stream), given any bytes within its size bound, terminates with either a validated value or a typed error, never reads past its limit and never panics. Valid values round-trip. Each named malformed class (truncation at an entry boundary, mid-entry and before the final flush; all-zero device; bad digest; escaping, duplicate, reserved, link and special entries; over-limit counts and sizes) is rejected. |
| I10 | Rebuilding Postgres from the bucket yields exactly the projection in section 3.2, loses no accepted job, and is idempotent. |
| I11 | One `job_id` has at most one spec. A submit with the same request hash returns the original job and pinned image; one with a different hash is a conflict and writes nothing. |
| I12 | A terminal decision was eligible, by the rules in section 2.3, at the instant it was recorded, and the published result is the recorded decision byte for byte. An acknowledged cancel is in the bucket. |
| I13 | Success is published only from a verified commit record; the stored `output.tar` hashes to the digest in the winning `outcome.json`. |
| I14 | GC deletes nothing while `flamed` can publish, and never deletes a spec, a result, an image manifest, a winning attempt's files, or a blob reachable from a spec or manifest. |
| I15 | Whatever a node's state directory holds when the agent starts (any files, any bytes), the agent starts and registers, and every kernel, rootfs and input it gives a VM hashes to the digest the spec names. Damage found on disk costs a re-fetch or a fresh identity, never a charged attempt and never a published result. |

### Power loss (question 4, D24)

Nick ruled that no Pi is power-pulled for now, and offered simulation as a substitute. A
power cut on a node does four things. Each is tested with real code, and none needs a
simulator.

| What the cut does | What tests it |
|---|---|
| The agent and every VM on the node stop at the same instant. | Slice 9 freezes the node's whole cgroup and then kills it with `cgroup.kill`, at each agent crash point and at generated instants. Slices 3 and 4 already kill the agent alone. |
| The node goes silent: no FIN, no reset, uploads left half sent. | The freeze holds every connection open and unanswered past the lease. `flamed` must act on its own clock (I7), as it would for a dead host. The slice 8 fault harness covers hung and reset connections one at a time. |
| The VM's output drive is torn mid-write. | The commit record is written last (section 4.1). I9 and I13 already reject every truncation class. |
| Files on the node's disk that were not yet synced are empty, short or garbage after restart. | I15, new: a property over generated state directories, on the real filesystem. |

Why not a simulated disk, the one place simulation was tempting: it would generate only the
states a model of the filesystem allows after a crash (unsynced data lost, renames
reordered). A Pi's SD card does not keep to that model; cheap cards drop writes they
acknowledged. The safe rule for a node is to trust nothing on its disk after a restart, and
the test for that rule is stronger and simpler than a simulation: any bytes at all, not only
the states a model predicts. `flamed` keeps no local state, and Postgres and the bucket are
real in every test, so a simulator would have nothing else to stand in for. If a component
ever has to trust local state across a restart without being able to check it (a local
journal of results not yet reported, say), a simulated disk scoped to that component is
the right tool, and Nick's exception is its authority.

Out of scope: power loss on the machine that runs Postgres and SeaweedFS. Postgres can be
rebuilt (I10). A bucket that loses writes it acknowledged is outside the guarantee.

## 8. Vertical slices

Each slice lands working end to end, with its harness and properties, before the next
starts. Every slice also updates `STATE.md`, `agent_work/` and the README demo table. The
contracts in section 2 are settled here; a builder who finds one wrong stops and files it
(AGENTS.md section 1) and does not redesign it.

### Slice 0 — Ground truth and skeleton

- **Demonstrable:** `make preflight` on vm-1 prints a report: KVM usable, the pinned
  Firecracker pair and kernel present with matching digests, cgroup v2 with `cgroup.kill`
  and a writable subtree, the launcher qualification table (section 6.1), Postgres
  reachable, SeaweedFS reachable with conditional writes behaving.
- **Harness:** `flame preflight --json`, built as one static artifact per architecture
  (`flame-linux-amd64`, `flame-linux-arm64`), run with explicit kernel and rootfs paths
  and digests. `--remote` adds the checks of section 4.2. The arm64 artifact is what runs
  on each Pi (section 9). Wraps and replaces `agent_work/scripts/kvm-smoke.sh`.
- **Oracle:** each row is pass, fail or `PENDING` with its evidence; the verdict is `PASS`
  only if every x86 row passed.
- **Built:** Go module, package layout from CODING-APPROACH.md, `compose.yaml`, `Makefile`
  with the four test budgets, `images/pins.env`, `agent_work/scripts/gate.sh`, the
  import-boundary check, the host-wide VM slot locks, cross-builds for linux/amd64 and
  linux/arm64.
- **Properties:** I9 for IDs and bucket keys (format and parse are inverse; no key of one
  kind is a prefix of another kind's key).
- **Decision recorded here:** SDK or config-file launcher, with the table in
  `docs/knowledge/`.

### Slice 1 — One job, one microVM, one machine

- **Demonstrable:** `flame run-local --image <dir> --input data.bin -- sh -c '…'` boots a
  microVM, runs the command, prints the exit code and log, and leaves the verified output
  in a directory. No control plane, no database, no bucket.
- **Harness:** `make demo-s1`: one case per row of the classification table in section 4.1
  that needs no control plane (success, valid empty output, non-zero exit, run timeout,
  output too large, guest crash, guest OOM, a chatty guest past the log cap), plus a guest
  that leaves children running, plus killing the launching process mid-run and showing no
  VMM survives. `make demo-s1-arm64`: the emulated-guest leg of section 9.
- **Oracle:** fixed fixtures; for each case the expected classification, exit code and the
  SHA-256 of the expected output payload. No database or bucket is consulted.
- **Built:** `flame-init`; `internal/guestio` (commit record and tar on a block device);
  `vmm.Runner` with the Firecracker implementation and the scripted test runner; per-attempt
  cgroup, parent-death signal, slot locks; disk reserve and log cap; the image recipe in
  `images/` (pinned CI kernel for both architectures, an Alpine rootfs with `flame-init`
  built with `mkfs.ext4 -d`, no loop mount, from one script that never executes ARM code).
- **Properties:** I9 for the drive format and tar streams, with separate generators for
  valid file trees and for each malformed class. I13. Classification is total and ordered:
  every combination of kill cause, VM exit and drive contents maps to exactly one row.
  Runner contract suite on both runners (few cases on Firecracker, since each boots a VM).

### Slice 2 — The first distributed job

- **Demonstrable:** `flame image push`, then `flame job submit` → `flamed` → Postgres → one
  registered agent → a microVM → the bucket → `flame job result` and `flame job logs`.
  The whole path, happy case, with the identities and the commit rule in their final form.
- **Harness:** `make demo-s2`: Compose up, push the image, submit five jobs (one failing),
  print the bucket tree and the rows. A second step runs the object-store contract harness
  against SeaweedFS and prints its table.
- **Oracle:** for each job, `result.json` exists, its winner's `outcome.json` matches it,
  `output.tar` hashes to the outcome's digest and to the fixture, and the row agrees with
  the bucket.
- **Built:** `internal/objstore` (interface, S3 adapter, in-memory fake, fault-injecting
  wrapper with barriers, presigning); blob store and node cache with pinning; the
  documents; `internal/control` (submit with its intent row, register, claim, heartbeat,
  complete, `Decide`); `pgstore` with migrations and sqlc queries; `internal/httpapi` with
  the DTOs and error shape; the agent's claim loop.
- **Properties:** I4, I11 and I12 as concurrent families on the fake and on SeaweedFS (N
  submitters of one ID with equal and different requests and a tag moved in between; N
  deciders with distinct proposals, with lost responses). The object-store contract suite
  on the fake and SeaweedFS: one winner for create-if-absent and compare-and-swap;
  read-after-write; a lost response where a *different* body won; listing in pages across
  many prefixes; an acknowledged write survives a SeaweedFS restart; a signed conditional
  PUT is honoured and a signed URL cannot write another key. Blob store: a blob read back
  hashes to its key; a corrupted download is rejected and not cached; the cache never
  exceeds its cap with two overlapping fetches near it; a pinned entry is never evicted.

### Slice 3 — The failure contract, one node

- **Demonstrable:** the same system survives what goes wrong: lost replies, an expired
  lease, a crashed `flamed`, a crashed agent, a job that fails every attempt.
  `flame job history` shows what happened.
- **Harness:** `make demo-s3`: 20 jobs including failures and a timeout; `flamed` killed
  (by recorded PID) at each named crash point in turn and restarted; the agent killed
  mid-run and mid-upload; the object store stopped for ten seconds while heartbeats
  continue.
- **Oracle:** every job terminal with exactly one result; specs = jobs submitted; no job
  charged more than `max_attempts`; every winner verified as in slice 2; no `ADMITTING` or
  `FINALIZING` row left; every convergence happened with no new user request.
- **Built:** the reaper (lease, deadline and session expiry; `ADMITTING` and `FINALIZING`
  sweeps; jobs running with no live attempt); the loss path with the outcome check; retry
  and dispatch limits; `claim_id` replay; heartbeat `seq`; `internal/crashpoint`.
- **Properties:** the stateful model on real Postgres over {submit, resubmit, claim,
  replay claim, heartbeat, duplicate and reordered heartbeat, complete, duplicate
  complete, fail, advance clock, restart control plane}: I1–I4, I7, I8, I11, I12. Concurrent
  families: renewal against expiry at the lease boundary; final expiry against a late
  success, with distinct payloads; overlapping claims for different jobs (I6). Kill-point
  tests for every point. I5: after generated faults stop, a fixed backlog finishes within
  the computed bound.

### Slice 4 — Nodes join and leave; cancel

- **Demonstrable:** agents started and stopped while work runs. `flame node ls` shows
  states and sessions. A drained node hands work back; a killed node's work is rerun
  elsewhere; a restarted agent takes its node over; a frozen one is fenced and rejoins;
  `flame job cancel <id>` stops a running job and a pending one.
- **Harness:** `make demo-s4` (the "churn" demo): three agents on vm-1, 30 jobs; kill one
  agent with SIGKILL by its recorded PID during launch and another during upload and
  **leave one down**; start a fourth; drain one; freeze one with SIGSTOP past the TTL and
  resume it; start a second agent on a copied state directory; cancel three jobs, one of
  them just as it finishes; start one agent with `--allow-no-vm`.
- **Oracle:** every job terminal with one result; every grant went to a node that was
  `ACTIVE` when it was granted (from `job_events`; an attempt still running on a
  `DRAINING` node is legal); each cancelled job's result is `CANCELLED` or the success
  that beat it, and the CLI printed the same; no VMM process and no attempt directory or
  cgroup is left on any node, including the one left down (checked on the host, not in
  SQL); the node without the capability was granted nothing; the copied-identity agent
  exited and did not loop.
- **Built:** session takeover and the fence reasons, drain, release, deregister, evict,
  self-fencing, leftover cleanup on agent start, join token, cancel in the API and CLI,
  capabilities.
- **Properties:** the model extended with {join, vanish, return with a stale session,
  restart with takeover, second agent on one identity, drain, release, cancel, late
  complete}: I1–I8, I12. Concurrent families: drain against claim; cancel against late
  success, final expiry and renewal, with `flamed` killed on both sides of the result
  write; duplicate and reordered Register. Reservations are conserved (I6) after every
  step.

### Slice 5 — Mixed architectures and the Pi cluster

- **Demonstrable:** an x86 node and ARM nodes in one cluster; a job with `arch: any` runs
  on either, pinned jobs only on a matching node.
- **Harness:** `make demo-s5` with vm-1 plus the Pis over Tailscale, following section 9.
  It prints three ARM results separately: cross-build, emulated guest, native Firecracker.
  Until a Pi passes, the native leg prints `VERDICT: PENDING (native arm64)`, the slice is
  recorded as "landed, Pi leg pending", and later slices do not wait for it.
- **Oracle:** every attempt ran on a node whose architecture is in the job's effective
  set; a job pinned to an architecture with no node stays `PENDING` with
  `no_eligible_node`; a job pinned to an architecture the image lacks was refused at
  submit.
- **Built:** per-arch manifests end to end, arch-aware claim, agent packaging for the Pi
  (systemd unit with a delegated cgroup, config file), per-arch boot arguments.
- **Properties:** I6 for architecture under generated mixed clusters; I5 distinguishes an
  eligible node that is offline (the job waits, then runs) from an impossible request
  (refused at submit).

### Slice 6 — Seeing it run

- **Demonstrable:** `flame job logs -f` follows a running job; `flame top` shows nodes,
  queue depth, queue age and running attempts; metrics are exported.
- **Harness:** `make demo-s6`: a job that prints for a minute, followed live from another
  terminal, with the delay between the guest printing a line and the CLI showing it.
- **Oracle:** the bytes the CLI showed equal the concatenation of the uploaded segments.
- **Built:** live log following, state snapshots and the telemetry adapter
  (CODING-APPROACH.md), bounded `job_events` retention.
- **Properties:** segments are numbered without gaps; for any chunking and any kill point,
  the concatenation of the uploaded segments is a prefix of the console bytes captured up
  to the cap; when an outcome exists it is exactly the first `min(captured, log_mib)`
  bytes and the outcome's byte count and truncation flag are right. After a host is lost,
  the log ends at the last uploaded segment, and that is the stated policy, not a failure.

### Slice 7 — Rebuild and offline garbage collection

- **Demonstrable:** `flamed rebuild` recreates Postgres from the bucket and starts a new
  epoch. `flame gc` reports what could be deleted. `flamed gc --delete` deletes it, and
  only while the cluster is stopped.
- **Harness:** `make demo-s7`: run a workload with agents still alive, drop the database,
  rebuild, rebuild again; then stop `flamed`, run GC, restart.
- **Oracle:** the rebuilt rows equal the projection in section 3.2 computed from the
  bucket (not a whole-table diff against the old database); the second rebuild changes
  nothing; agents from the old epoch were fenced and their late completions refused;
  unfinished jobs ran again and finished; after GC every retained spec, image tag and
  winning attempt was read back and verified, blob by blob.
- **Built:** rebuild (paginated listing), the epoch record, a bucket audit that reports
  specs with no row, and GC. **Destructive GC is offline maintenance** (B7): `flamed`
  holds a shared Postgres advisory lock while it serves; `flamed gc --delete` takes it
  exclusively, so it cannot run beside a serving `flamed`, then waits out the signed-URL
  lifetime so no upload authorised earlier can still land, then marks and sweeps; it
  re-checks that it still holds the lock before the first delete and after every 16, and
  stops if it was lost (Nick, 2026-12-23). Since
  every write to the bucket is either `flamed`'s or made through a URL `flamed` signed,
  that excludes submits, image pushes, staging uploads and completions. A grace period is
  not relied on. The deletion set: attempt directories that did not win, for terminal
  jobs; attempt directories of earlier epochs; blobs unreachable from every spec and every
  image manifest. Never: specs, results, manifests, winners.
- **Properties:** I10 from any state the model can reach, including with old agents alive,
  partial uploads, lost attempts with no objects and abandoned attempts. I14: the
  old-blob race (GC marks a blob, a submit reuses it) is attempted and the lock refuses it.

### Slice 8 — Hardening

- **Demonstrable:** Firecracker under the jailer; overload on the API answered with 429
  rather than slowness.
- **Harness:** `make demo-s8`: a job that tries to exhaust memory and a fork bomb, both
  contained; a host disk filled to the reserve; a submit flood answered with fast
  rejections while running work is unaffected.
- **Oracle:** running jobs finished correctly through the flood; a rejected submit left
  no `spec.json` and no `jobs` row (input blobs it uploaded earlier may remain; they are
  unreachable and GC's to collect).
- **Built:** jailer integration, admission control and rate limits, the fault harness for
  the HTTP boundary (slow, hung, reset connections).
- **Properties:** admission never accepts past the configured bound.

### Slice 9 — A node loses power, without pulling any

Added 2026-12-23 after Nick's ruling on question 4. It follows slice 8 and changes no
earlier slice.

- **Demonstrable:** a node running jobs stops the way a powered-off host does and comes
  back with a damaged state directory. Every job still finishes with the right bytes.
- **Harness:** `make demo-s9`: three agents on vm-1, each a systemd unit with its own
  cgroup, running a workload. For one node the harness freezes the unit's cgroup (agent
  and VMMs together, connections left open), waits past the lease, then kills the cgroup.
  It then damages the state directory: cache entries cut short, zeroed or overwritten,
  `.part` files left behind, `node_id` and the session file torn, a stale `attempts/`
  tree. It restarts the agent. This repeats with the cut at each agent crash point and at
  generated instants.
- **Oracle:** from the bucket and the database: every job is terminal with one result and
  the expected output digest; the attempt running at the cut is `LOST` and charged once;
  no attempt after the restart failed because of a local file; no VMM of the cut node
  survived; the restarted agent fetched again exactly the blobs that were damaged.
- **Built:** the cache checks every entry against its digest before first use in each
  agent life and drops what does not match. Today it trusts any file with a digest for a
  name: `NewBlobCache` in `internal/agent/cache.go` indexes such files as ready, and
  `fetch` renames without syncing, so a power cut can leave an empty file under a valid
  name that is then handed to a VM. Also: sync the file and its directory before a cache
  entry counts as ready (cheap, and not what correctness rests on); validate `node_id` and
  the session file and regenerate them when damaged; a `power_cut <node>` helper in
  `scripts/lib-demo.sh`.
- **Properties:** I15, with rapid generating state directories and the scripted runner
  checking the digest of everything it is handed. I2 and I7 for a node that is silent with
  its connections held open.

**Later, not scheduled:** cache-aware placement (prefer the node that already has the
blobs). It waits until baseline placement and rebuild have passed (S10).

Slices 5 and 6 are independent of each other and of 7, so they can be built in parallel
once 4 lands. Slice 9 needs 4 and 8. Slice 8 moves earlier if Nick wants other people's code on the cluster.

## 9. The Pi cluster: approach, front-loaded

The Pis are ARM. What that changes, and what is done before they return.

**Update, 2026-12-23.** The four Pis are Pi 3 Model B boards and cannot run Firecracker
(section 0). The native result stays `PENDING` until Nick provides arm64 hardware whose KVM
has a GIC: a Pi 4 or 5 (GICv2, outside upstream testing) or a Graviton or Ampere machine
(GICv3). The runbook below applies to that hardware unchanged. Until then the emulated
guest is the only arm64 result that can run.

**Three separate ARM results** (S7), never merged into one:

| Result | What it proves | Where | Status today |
|---|---|---|---|
| Cross-build | Every binary builds for linux/arm64 with `CGO_ENABLED=0`. | the gate, from slice 0 | to do |
| Emulated guest | The exact arm64 kernel, rootfs and `flame-init` run the guest protocol: same input, verified output and commit record, clean power-off. | QEMU on vm-1, slice 1 | QEMU installed (D25); the guest boots to `flame-init`; the driver in `scripts/demo-s1-arm64.sh` is to do, so the leg reports `PENDING` |
| Native Firecracker | Firecracker and KVM run that guest on arm64 hardware, driven by the agent. | arm64 hardware with a GIC | **pending**; impossible on the Pi 3 boards |

The emulated profile is pinned and was booted on vm-1 on 2026-12-23:
`qemu-system-aarch64 -machine virt -cpu cortex-a72 -nic none -display none -no-reboot`,
virtio-mmio block devices (`-device virtio-blk-device`), and a PCI 16550 serial port
(`-device pci-serial`) as the console. The pinned kernel has the 8250 driver and no PL011,
so the console is `ttyS0`, the same name and boot arguments as under Firecracker; v1 of
this plan said PL011 and `ttyAMA0`, which prints nothing with this kernel. `-nic none` is
needed because QEMU's default network card wants a ROM file that is not installed, and
guests have no network anyway. `-no-reboot` turns the guest's `reboot(2)` into QEMU exit 0.
The emulated leg does not test Firecracker, KVM or any real interrupt controller, and says
so.

**What differs from x86**

| Area | x86_64 (vm-1) | aarch64 (Pi) |
|---|---|---|
| Firecracker binary | v1.19.0 release, x86_64 | v1.19.0 release, aarch64, pinned digest |
| Guest kernel | CI `vmlinux-6.1.155` (ELF) | CI kernel 6.1.155 for aarch64 (`Image` format), pinned digest |
| Guest rootfs | amd64 userland | arm64 userland. Nothing is shared but the recipe. |
| Boot arguments | `console=ttyS0 reboot=k panic=1 pci=off` | `keep_bootcon console=ttyS0 reboot=k panic=1` per the Firecracker guide; **confirmed on the device**. |
| Power-off | Firecracker exits on the guest's reboot | PSCI; same `reboot(2)` in `flame-init`; **confirmed on the device**. |
| Interrupt controller | emulated APIC | Firecracker asks KVM for a GICv3 and falls back to GICv2 (Astra's reading of the source). A Pi has a GICv2. The open question is whether the Pi's kernel and KVM create and run that device; **the preflight answers it**. |
| Host page size | 4K | Firecracker validates 4K hosts only. Pi 5 kernels default to 16K. If `getconf PAGESIZE` is not 4096 the Pi must boot a 4K kernel: Nick's call. |
| Resources | 7 GiB, SSD | likely less RAM, SD-card I/O. Small blob-cache cap, fewer slots per node. |

**Design choices already made so the Pis are an addition, not a port**

- Image manifests carry per-architecture digests from the first version.
- Jobs default to `arch: any`; nodes report architecture and capabilities at registration.
- Host-side data transfer is pure Go with no `mkfs` or mounts.
- One source tree builds a separate native binary per architecture, in the gate.
- The agent only dials out and holds no bucket credentials.

**When the Pis return (runbook, becomes `docs/pi-cluster.md` in slice 0)**

1. Per Pi, record: model, RAM, OS and kernel version, `getconf PAGESIZE`, `uname -m`,
   whether `/dev/kvm` exists, cgroup version, free disk, storage type. Save to
   `docs/knowledge/`.
2. Copy to one Pi: `flame-linux-arm64`, the pinned aarch64 Firecracker release, and the
   arm64 kernel and rootfs. Run `flame preflight` **as the service user**, with those
   paths and digests, and `flame preflight --remote` against vm-1. It reports each
   "confirmed on the device" item as pass or fail with the error text, and runs the
   launcher qualification of section 6.1.
3. Start one agent on that Pi against `flamed` on vm-1 with a cold cache: claim, run,
   upload, stop. Only when this passes is the native result `PASS`.
4. Roll out to the other three; run `demo-s5`, then `demo-s4`'s churn on the mixed cluster.
5. Record timings (boot, blob fetch, job overhead) next to vm-1's.

Changing a Pi's kernel or boot configuration waits for Nick's word and is never done on an
agent's initiative. Pulling the power on a Pi as a test is not done: Nick ruled "not for
now" on 2026-12-22, and slice 9 tests that failure without it.

If the preflight shows Firecracker cannot run on these Pis at all, they cannot run jobs:
they may register without the capability and receive nothing, and Nick decides what next.

## 10. Decided by this plan

| # | Decision | Reason in one line |
|---|---|---|
| D1 | Work is a batch job: one command, one fresh microVM, files in, files out. | The smallest model that exercises everything Nick listed. |
| D2 | At-least-once execution, one committed result enforced by create-if-absent on `result.json`. | The store checks the token; no clock or lease has to be trusted. |
| D3 | Intent in Postgres, commit in the bucket, confirm in Postgres; Postgres is rebuildable. | The bucket alone makes a fact true; the intent orders deciders and makes interrupted steps findable. |
| D4 | Membership, leases and the queue live in Postgres, not the bucket. | Heartbeat-rate data exceeds what conditional writes on one object sustain. |
| D5 | Agents pull; nothing dials a node. | Dynamic membership and NAT'd Pis work with no network setup. |
| D6 | HTTP/JSON on the standard library, not gRPC, with versioned DTOs and one error shape. | Harnesses and Nick can drive it with curl; the contract is in the DTOs, not the framework. |
| D7 | Guests have no network; data moves on raw block devices with a commit record written last. | Removes TAP, NAT and IP allocation; a torn write can never look complete. |
| D8 | One Firecracker pair (v1.19.0, kernel 6.1.155). The SDK is used only if a pinned version passes the job-path qualification; otherwise the config-file launcher. | The SDK's last release is from 2022; the launcher is proven by hand. |
| D9 | No host-process runner. VM jobs need the `firecracker` capability; tests use a scripted runner that is not shipped. | A host process is a different job with no isolation. *(Replaces v1's process runner.)* Settled by Nick, 2026-12-22. |
| D10 | Failed, timed-out and lost attempts are charged against `max_attempts`; abandoned ones are not; all dispatches count against `max_dispatches`. | Bounds jobs that kill nodes and bounds drains. |
| D11 | A late success from a lost attempt of the current epoch may win while the job is undecided; a late failure is ignored. | Never throw away finished work; never double-charge. |
| D12 | One `flamed` in v1, written so that more could run later. | Deciders are ordered by row locks, not by process memory. |
| D13 | Postgres 17 and SeaweedFS 4.48 under Compose for development. | Already on vm-1 with known behaviour. |
| D14 | Property tests use an injected clock and real Postgres; concurrency is tested with real concurrent calls and I/O barriers; no simulator. | Nick's testing direction for this project. |
| D15 | Read-only shared rootfs; scratch space is a sized tmpfs in guest memory. | No per-VM copy of the image; no state survives an attempt. |
| D16 | No jailer until slice 8; per-attempt cgroups and parent-death kill from slice 1. | Only Nick's work runs until then, but an orphan VM is a correctness problem now. |
| D17 | The client names the job; `job_id` is the idempotency key. | One durable identity per submission, decided before anything is written. |
| D18 | Attempt IDs are never-reused UUIDs; sessions are random; retry budgets are per recovery epoch. | Two executions can never share bucket paths; no ledger write on the claim path. |
| D19 | Every terminal proposal goes through `Decide`; cancel is a terminal decision, acknowledged after `result.json` is written. | One rule for cancel, expiry, failure and late success. |
| D20 | Only `flamed` holds bucket credentials; everyone else gets signed URLs for single keys. | Writer authority from the first distributed slice, and what makes offline GC enforceable. |
| D21 | One `output.tar` per attempt, not a file tree. | One write commits the output; one hash verifies every winning byte. |
| D22 | Destructive GC runs only with `flamed` stopped; `flame gc` reports. | A grace period cannot make concurrent GC safe. |
| D23 | Placement is oldest-first per node, stopping at the first job that does not fit. | Makes the progress guarantee true. |
| D24 | No simulation is added for power loss, though Nick allowed it. A node trusts nothing on its disk after a restart (I15), and a cut is tested by freezing and killing the node's cgroup (slice 9). | A test over any bytes on disk is stronger than a simulated crash model, and holds on storage that breaks the model. |
| D25 | `qemu-system-aarch64` is installed on vm-1 for the emulated ARM leg, with a PCI serial console (section 9). | 79 MB; with the Pis unable to run Firecracker it is the only arm64 result that can run at all. |

## 11. Nick's call

1. **Is batch the right meaning of "work"?** If the real target is long-running services or
   interactive agent sandboxes, D1 and D7 change and so does half the plan.
2. **Will jobs need network access** (package installs, API calls)? D7 says no for now.
3. **Which document is "the object-storage-as-infrastructure book"?** This plan used the
   2026-11-15 research in agentic-platforms-ideas (section 0). Point to the right one if
   that is wrong.
4. **The Pis.** *Partly settled.* Power-pull test: **not for now** (Nick, 2026-12-22). Nick
   also allowed simulation for this class of test if Fable judged it worth adding.
   **Fable's decision: no simulation (D24).** A power cut is tested by slice 9 with real
   processes and a real filesystem, and the one new rule it needs, that a node trusts
   nothing on its disk after a restart (I15), is checked over arbitrary bytes, which a
   simulated disk would only approximate; section 7, "Power loss", has the full reasoning.
   Models and OS are now known: four Pi 3 Model B boards, which cannot run Firecracker
   (section 0). **Still open for Nick:** whether to provide arm64 hardware with a GIC (a
   Pi 4 or 5, or a Graviton or Ampere machine). Without it the native ARM result stays
   `PENDING`.
5. **May `qemu-system-aarch64` be installed on vm-1?** *Settled:* Nick left it to Fable
   (2026-12-22). **Fable's decision: installed (D25).** It cost 79 MB of the 27 GiB free
   and runs nothing in the background. The pinned arm64 kernel and rootfs boot under it to
   `flame-init` in about 3 s, so the leg is cheap to run in the gate's VM budget. It is now
   the only way to run the arm64 guest at all. Trying it also showed the plan's console
   profile was wrong for this kernel, which is corrected in section 9. What remains is the
   driver for `make demo-s1-arm64`, a small build item; until it lands the leg reports
   `PENDING`.
6. **Will anyone else's code run on this cluster?** If yes, slice 8 moves ahead of 5.
7. **Where does it run for real** after the lab: stay on SeaweedFS and Compose on vm-1, or
   move to S3 or R2 and a hosted Postgres? Any other store must first pass the slice 2
   contract suite.
8. **If the SDK fails the qualification**, the plan uses the config-file launcher (D8).
   Nick named the SDK, so this is his to veto.
9. **Build seats.** The plan assumes Opus builds and Fable reviews, per the machine
   protocol, one fresh agent per slice.
10. **Should a node without KVM ever run work as a host process?** *Settled:* **no**
    (Nick, 2026-12-22). Assume KVM; this is a Firecracker platform. D9 stands as a ruling,
    not a default.

## 12. Record of the critique

Astra's critique (2026-12-23) raised 7 blocking points, 13 should-fix points and 3 nits.
Fable's dispositions; the full reasons are in
`/root/runs/flamethrower-2026-12-22/plan-final-response.md`.

| ID | Disposition | Where it landed |
|---|---|---|
| B1 | Accepted | 2.1, I11, D17 |
| B2 | Accepted; per-epoch budget chosen over a grant ledger | 2.1, 2.2, 3.2, I3, D18 |
| B3 | Accepted; the serializer is the job row lock | 2.3, I12, D19 |
| B4 | Accepted | 2.4, 2.5, I6–I8 |
| B5 | Accepted; intent rows instead of bucket listing for discovery | 2.3, slice 3, testing layer 4 |
| B6 | Accepted | 4.1, I9, I13 |
| B7 | Accepted | slice 7, I14, D22 |
| S1 | Accepted | 1, 2.4 (Claim), I5, D23 |
| S2 | Accepted | 2.4 |
| S3 | Accepted | 2.4, slice 1, slice 4 |
| S4 | Accepted | 2.1, 4 |
| S5 | Accepted | 6.2, D9 |
| S6 | Accepted; the SDK keeps first refusal because Nick named it | 0, 6.1, D8 |
| S7 | Accepted | 9 |
| S8 | Accepted; by signed URLs, from slice 2 | 3.1, 4.2, D20 |
| S9 | Accepted; multipart is not used, so not probed | 2.3, slice 2 |
| S10 | Accepted | 8 |
| S11 | Accepted | 7 (layer 3) |
| S12 | Accepted | 7, every slice's oracle |
| S13 | Accepted | 2.5, 5 |
| N1 | Accepted | I9 |
| N2 | Accepted; priority removed from v1 | 2.1, 3.2 |
| N3 | Accepted | 4, slice 0, 9 |
