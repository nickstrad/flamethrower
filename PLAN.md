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
| Firecracker validates 4K-page hosts only. | Its `docs/kernel-policy.md`, fetched 2026-12-23. `flame preflight` checks the page size. |
| The Firecracker Go SDK's last release is old, but the repository is alive. | Latest tag v1.0.0, 2022-08-31. `go list -m …@main` gives `v1.0.1-0.20261110195418-ef254567cf5d` (2026-11-10). The one recorded SDK-driven boot on this machine cannot be reread (its code is gone). Treated as a risk (section 6.1). |
| SeaweedFS conditional writes behave like S3's on one server. | walfleet probe, 2026-11-20 (`/root/Software/walfleet/agent_work/probes/seaweedfs-s3/RESULT.md`): `If-None-Match: *` and `If-Match` return 412 correctly, one winner in every concurrent round, with aws-sdk-go-v2. **Not tested there**, and owed by slice 2: restart after an acknowledged write, a lost response with a different winning body, paginated listing, presigned conditional PUTs. |
| Ports 5432, 8333 and 18333 on vm-1 belong to other projects. | `docker ps`. Flamethrower's compose file uses its own ports. |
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

The picture above is the plan's. The system as built is drawn from the code, with every box
and arrow traced to a package, route or call, in [docs/diagram/](docs/diagram/README.md)
(section 13.4), and AGENTS.md section 5 keeps those diagrams current.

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
            "amd64": {"kernel": "sha256:…", "rootfs": "sha256:…", "boot_args": "…"}},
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
  version, agent version, protocol, join token, supersedes?)`. A protocol number other
  than `flamed`'s own is refused `409 protocol_mismatch`, not retryable, and changes
  nothing; an agent that sends no protocol (built before D38) speaks protocol 1. The agent
  version is recorded on the node row, and `flamed` logs a warning when it differs from its
  own (D38). Idempotent: repeating it for the node's current
  session returns the same answer. For a node with a *different* live session it is
  refused (`409 node_busy`) unless `supersedes` names that live session's ID; a
  `supersedes` that names no live session is ignored when the node has none, and refused
  `node_busy` when another is live. The agent keeps the session file in the state
  directory, so a restarted agent can take over at once, and only it can. The file is
  written **before** Register (section 13.1): it names the new session, then the sessions
  that may still be live from before, newest first (at most four). A restart tries each
  as `supersedes` in turn while the answer is `node_busy`, so a crash on either side of
  Register costs no session-TTL wait; after Register succeeds the file names the new
  session alone. The superseded session's attempts go through the loss path below.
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
| `PUT /v1/nodes/{node_id}/sessions/{session_id}` | Register; same session → same answer. Another protocol number → `409` `protocol_mismatch`, not retryable; the agent exits 3 and is not restarted (D38). |
| `POST /v1/sessions/{session_id}/heartbeats` | `seq` not above the last accepted → no change. |
| `PUT /v1/sessions/{session_id}/claims/{claim_id}` | Same `claim_id` → same grants. |
| `POST /v1/attempts/{attempt_id}/uploads` | Signed URLs under that attempt's prefix only: a create-if-absent PUT per name, each with a signed `HEAD` of the same key (`head`) for the check that follows a 412 (section 2.3, D32); repeatable. |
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
| `nodes`, `sessions` | Membership: node ID, name, arch, capabilities, capacity, the agent version of its latest Register (D38), state (`ACTIVE`/`DRAINING`/`LOST`/`LEFT`), current session, last accepted `seq`, `last_heartbeat_at`. | Nodes register again. |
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
   cannot reserve waits inside the stage budget. With the jailer on (the default, D36) a
   cache entry is mode 0440 to the jail's group, never writable, in a 0700 directory, so a
   jailed attempt hard-links the kernel and rootfs into its chroot instead of copying them.
3. **Stage.** A per-attempt directory holds the **input drive**, the **output drive** (a
   sparse file of `output_mib` + one block), the console log spool and the launcher's
   files (a config file for the config-file launcher; an API socket only if the SDK
   launcher is the one in use). The agent claims nothing while free disk under its state
   directory is below a reserve (default 2 GiB) plus the full, non-sparse size of every
   staged drive and log cap.
4. **Boot.** Firecracker starts inside the attempt's cgroup, under the jailer unless the
   agent was told `--jailer=off` (D36), with the kernel, the rootfs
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
mounts, identical pure-Go code on the host and inside the guest (`internal/guestio`).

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
  commits a record with the `overflow` flag and no payload. If `/work/out` holds a link
  or special file, or breaks a tar limit, the guest commits a record with the `invalid`
  flag and no payload (D32), so the host reads `output_invalid`, not `guest_crashed`. The
  two flags are exclusive. A reader that predates `invalid` rejects the record as an
  unknown flag, which is also `output_invalid`; the format version and `init_contract`
  do not change.

How the agent classifies an attempt, in this order of precedence:

| # | What happened | Attempt state, reason |
|---|---|---|
| 1 | The agent killed the VM for a stop request or self-fence | no outcome; reported `stopped` |
| 2 | The agent killed the VM at the run deadline | `TIMED_OUT` (even if a commit record is present) |
| 3 | Stage or collect budget ran out; a stage or collect step failed for another reason before its budget ended (D32); a blob failed its digest; the attempt's own upload key holds a different object (section 2.3) | `FAILED` `stage_timeout` / `collect_timeout`; `stage_failed` / `collect_failed`; `blob_corrupt`; `artifact_conflict`. A collect that cannot write `outcome.json` is reported in the heartbeat's `stopped` list with the same reason and charged through the loss path |
| 4 | The VM exited; block 0 is all zero | `FAILED` `guest_crashed` (covers guest OOM: the kernel panics and the VM exits) |
| 5 | Block 0 or the payload fails any check above, or a valid record with the `invalid` flag (D32) | `FAILED` `output_invalid` |
| 6 | Valid record with the `overflow` flag | `FAILED` `output_too_large` |
| 7 | Valid record, exit code ≠ 0 | `FAILED` `exit_nonzero`; the output is still uploaded |
| 8 | Valid record, exit code 0 | `SUCCEEDED` |

**The jailer** (chroot, dropped privileges, seccomp) arrived in slice 8 and is on by
default since D36: `flame-agent` runs every VMM under the jailer beside its Firecracker
binary unless told `--jailer=off`, and refuses to start when the jailer is on and cannot be
used (not root, binary missing, digest not the pin). Tests and demos that run unjailed say
so. What a jailed VMM gets: `docs/knowledge/jailer.md`.

### 4.2 Networking assumptions (all of them)

1. The agent and the CLI reach `flamed` at its **advertised URL**. `flamed` has a listen
   address and an advertised URL, configured separately; it binds the interface named, not
   every interface. For a node on another host the advertised URL is the control host's
   tailnet address (D40: nickstradlab's, with the agents on vm-1).
2. The agent and the CLI reach the object store at its **advertised S3 endpoint**, with
   signed URLs only. A Compose service name or a loopback address is not an advertised
   endpoint; `flame preflight --remote`, run on the node as the service user, checks both
   addresses, DNS and a signed round trip before an agent is started there.
   The address check is a row of its own (`remote: object store address`): it reads the
   host of a URL `flamed` signs and fails, naming the setting to change, when that host is
   a loopback address behind a `flamed` reached at another address, or a name that does
   not resolve on the node (D40; before it, such a URL showed only as a transport error in
   the round trip). Both hosts are judged by the addresses they resolve to on the node, not
   by spelling: a name that resolves to loopback there (an alias, `localhost.`) is
   loopback, and an alias of loopback on both sides is still one host. The two sides are
   held to different rules: the store's name is loopback when any of its addresses is (a
   dialer may pick that one), while `flamed` counts as on the node only when every address
   of its name is loopback, so one loopback answer among others does not excuse a loopback
   store address.
   `install-node.sh` runs it and enables the agent's unit only on `PASS` (D35). The
   production Compose file publishes only the S3 port, on the address given as
   `--s3-bind` to `install-control.sh` (D39).
3. Only `flamed` reaches Postgres. Postgres listens on loopback or the Compose network;
   the production Compose file publishes it on `127.0.0.1` only.
4. Nodes accept no inbound connections: an agent holds no listening socket and the
   control host never dials a node. `make demo-cluster` checks both on two hosts (D40).
5. Guests have no network. Data goes in and out on block devices; logs go out on the
   console.
6. No TLS inside the tailnet in v1 (WireGuard already encrypts it). Agents present a shared
   join token; the CLI presents an API token. `flamed serve` refuses to start without both,
   and the agent without its join token, unless `--dev-no-auth` (D37). The tailnet provides reachability, not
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
| CLI | `github.com/spf13/cobra` v1.10.2, the current release (moved from v1.0.0 by chunk n5-agent, PLAN.md 13.1): released 2025-12-03, Apache-2.0, repository active (last push 2026-12-19, 536 open issues and pull requests on 2026-12-25). Its default `completion` command is switched off so the command set stays the documented one | `internal/cli`, `cmd/` |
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
Two Compose files (D39, chunk n2-install): `compose.yaml` at the root is the development
stack every worktree shares (project `flamethrower`, ports 25432 and 28333, development
credentials, the S3 identity inline so nothing depends on the checkout's path; scripts
start it with `scripts/deps-up.sh`, which runs `up` only when a service is not healthy);
`deploy/compose/compose.yaml` is production (project `flamethrower-prod` by default and
never `flamethrower`, Postgres on loopback 35432, the S3 endpoint on the address nodes dial,
port 38333, credentials and volume sizing from the control plane's `control.env`, named
volumes, health checks the `flamed` unit waits on). Deployment is a release directory
(`make release`) installed by `install-control.sh` (`--system` or `--user`) and
`install-node.sh`; procedures in `docs/runbook.md`.

Platform rules: every binary builds for linux/amd64 only (D26); `preflight` and
`run-local` are Linux-only and live in `_linux.go` files with a stub elsewhere.
`flame-init` imports the standard library, `x/sys` and `internal/guestio` only; the
import check enforces it.

Deliberately not used: an ORM; a message broker (Postgres is the queue); a gossip or
consensus library (Postgres is the membership table); gRPC (D6); testcontainers (Compose
plus environment-gated tests is the house pattern).

## 6. Risks

### 6.1 Which launcher drives Firecracker

One version pair: **Firecracker and jailer v1.19.0**, guest kernel **6.1.155** from the
Firecracker CI bucket, pinned by SHA-256 in `images/pins.env`
(the same pins as lab-tools `firecracker/fc-common.sh`). On vm-1 the install at
`/opt/lab-firecracker` is used by explicit path, read-only, and `flame preflight` checks
every file's digest. That install comes from a lab-tools branch. Fable's review
(2026-12-23) did not pass the branch: a failed smoke-rootfs build is recorded as done, and
its README has factual errors. Neither finding touches what Flamethrower uses, which
is the two release binaries, taken from a tarball checked against the published SHA-256 and
checked again by digest at every preflight. So on vm-1 that install stays what the tests
and demos use, read-only. **Install ownership (D35, chunk n2-install):** every other node
gets its own copy from `install-node.sh`, run as root from a release directory: it downloads
the same pinned release tarball and guest kernel (or takes them by path, offline), checks the
tarball, both binaries and the kernel against `pins.env` before installing anything, and
installs them under `/opt/flamethrower` (`bin/firecracker`, `bin/jailer`,
`images/x86_64/vmlinux`, beside `flame`, `flame-agent`, `pins.env` and the release's guest
rootfs), recording every path it creates so `--uninstall` removes exactly those. It never
writes `/opt/lab-firecracker` or `/usr/local/bin/firecracker`. `flame preflight` and
`flame run-local` find pins, images and the Firecracker pair by layout: `FLAME_HOME` when
set; else the release the binary was installed from (`pins.env` beside its `bin/`); else a
checkout when the working directory holds `images/pins.env` (Firecracker at the pins'
`FC_PREFIX`, `/opt/lab-firecracker`); else `/opt/flamethrower`. A preflight `INFO` row
names the layout used. `flame-agent` carries `images/pins.env` in its binary and,
with the jailer on (D36), refuses a jailer whose SHA-256 is not `JAILER_BIN_SHA256_X86_64`
unless told another digest (`--jailer-sha256`). Every binary reports its version, commit
and protocol number with `--version` (D38).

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
`docs/knowledge/`.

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
| I14 | *(Amended 2026-12-25, D33 and D34; section 13.3.)* Nothing is ever deleted from the bucket except by offline GC, online GC or retention. None of them deletes a spec, a result, a kept attempt's files (the winner, or a failed job's final attempt) of a job that has not expired, an image manifest, or a blob reachable from an image manifest or from the spec of a job that has not expired. Offline GC deletes nothing while `flamed` can publish. Online GC deletes a blob only after condemning it, and no submit or tag write that names a condemned blob is accepted. Retention deletes a job's objects only after the job has been terminal for the retention age, and deletes the spec first. |
| I15 | Whatever a node's state directory holds when the agent starts (any files, any bytes), the agent starts and registers, and every kernel, rootfs and input it gives a VM hashes to the digest the spec names. Damage found on disk costs a re-fetch or a fresh identity, never a charged attempt and never a published result. |

### Power loss (question 4, D24)

Nick ruled that no node is power-pulled for now, and offered simulation as a substitute. A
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
reordered). Cheap storage such as an SD card does not keep to that model; it can drop
writes it acknowledged. The safe rule for a node is to trust nothing on its disk after a restart, and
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
- **Harness:** `flame preflight --json`, built as one static linux/amd64 artifact
  (`flame-linux-amd64`), run with explicit kernel and rootfs paths and digests.
  `--remote` adds the checks of section 4.2. Wraps and replaces
  `agent_work/scripts/kvm-smoke.sh`.
- **Oracle:** each row is pass, fail or `PENDING` with its evidence; the verdict is `PASS`
  only if every row passed.
- **Built:** Go module, package layout from CODING-APPROACH.md, `compose.yaml`, `Makefile`
  with the four test budgets, `images/pins.env`, `agent_work/scripts/gate.sh`, the
  import-boundary check, the host-wide VM slot locks, static builds for linux/amd64.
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
  VMM survives.
- **Oracle:** fixed fixtures; for each case the expected classification, exit code and the
  SHA-256 of the expected output payload. No database or bucket is consulted.
- **Built:** `flame-init`; `internal/guestio` (commit record and tar on a block device);
  `vmm.Runner` with the Firecracker implementation and the scripted test runner; per-attempt
  cgroup, parent-death signal, slot locks; disk reserve and log cap; the image recipe in
  `images/` (the pinned x86_64 CI kernel, an Alpine rootfs with `flame-init` built with
  `mkfs.ext4 -d`, no loop mount, from one script that never executes guest code).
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

### Slice 5 — Architecture-aware placement and agent packaging

- **Demonstrable:** jobs run only on a node whose architecture and capacity fit them; the
  agent runs as a systemd service with a delegated cgroup. The platform is x86_64 only
  (D26), so amd64 is the one architecture a node, a manifest or a pin may name.
- **Harness:** `make demo-s5` on vm-1: one amd64 node run as a transient systemd unit with
  `Delegate=yes` and `--cgroup-root self`.
- **Oracle:** every attempt ran on a node whose architecture is in the job's effective
  set; a job no node can hold stays `PENDING` with `no_eligible_node` and is never
  dispatched; a job pinned to an architecture the platform does not support is refused at
  submit and writes nothing; stopping the service drains and deregisters the node.
- **Built:** per-arch manifests end to end, arch-aware claim, agent packaging (systemd unit
  with a delegated cgroup, config file).
- **Properties:** I6 for architecture and capacity under generated clusters; I5
  distinguishes a job whose only eligible node has not joined yet (the job waits, then
  runs) from an impossible request (refused at submit).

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

### The cluster leg — two hosts (D40; not a numbered slice)

Added 2026-12-25 (survey item N1). It changes no slice; it runs what slices 2 to 8 built
on two machines, installed from a release (D35, D39) and not from a checkout.

- **Demonstrable:** the control plane (`flamed`, Postgres, SeaweedFS) on nickstradlab as
  an unprivileged user, two agents on vm-1 as root, every connection between them across
  the tailnet: join, image push, jobs with inputs, live logs, results; a drain; an agent
  killed mid-job; `flamed` killed mid-job and restarted by its unit; the link cut for
  longer than the session TTL.
- **Harness:** `make demo-cluster` (`scripts/demo-cluster.sh`), run as root on vm-1, given
  the control host's ssh destination and tailnet address. It needs the second host, so it
  is **not** part of the gate or of CI. A run records what it is about to do in a state
  file before doing it (under `/var/lib/flamethrower-demo/`, root's and mode 0700, read as
  data and never executed); `scripts/demo-cluster-recover.sh` finishes the teardown of a run
  that died, from that file alone. `make demo-cluster-lab-agent` is the staged leg, an
  agent on the control host: a read-only probe that always prints `PENDING`. It has no
  runnable half and no part of that leg has ever executed; the node install on that host
  is its owner's to make, as root, from a release root owns (or a bounded method the
  owner approves).
- **Oracle:** the control host's own `flame debug audit --blobs`, run there against its
  Postgres and bucket, passes with the expected state and output digest of every job, and
  there is one `result.json` per job submitted; every signed URL `flamed` hands out names
  the tailnet address, and every connection observed from the agents' slice (from before
  the first agent starts, through every restart) and from the CLI's cgroup went to that
  address on `flamed`'s port or the S3 port (recorded on vm-1 by an nftables table the
  harness adds and removes; the installer's own preflight and downloads are not observed
  by cgroup); the image crosses the link to a node once (absent from its cache before the
  first job, the same files and no second transfer at the second); no agent holds a
  listening socket at the instants sampled and no new IPv4 flow from the control host
  reached vm-1; Postgres' port refuses vm-1; the job running when an agent
  was killed, and the one running when the link was cut, each ran again and have one
  result, and the one running when `flamed` was killed finished on its first attempt;
  during the cut `flamed` shows both nodes `LOST` and the agent kills its VM by itself,
  and afterwards both agents are the processes they were before it (PID, start time,
  restart count); no VMM, attempt directory or cgroup is left on vm-1; after the
  uninstall nothing of the run is left on either host except the download cache on vm-1
  and the pulled images on the control host, and the control host's other services are
  as they were.
- **Built:** the harness, its recovery command and their selftest
  (`agent_work/scripts/demo-cluster-selftest.sh`: the failure paths, on vm-1 alone);
  the `remote: object store address` preflight row (section 4.2);
  `install-control.sh --compose-bin`, for a control host whose Docker has no Compose
  plugin and whose operator has no root to add one (nickstradlab is one); the two-host
  section of `docs/runbook.md`; the deployment view in `docs/diagram/`.
- **Properties:** none new. The leg is a demonstration on real hosts; the properties of
  slices 2 to 8 hold the contracts it exercises.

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

## 9. Host architecture: x86_64 only

Flamethrower runs on x86_64 hosts with KVM, and nothing else (D26). Every binary is built
for linux/amd64; the guest image is the pinned x86_64 kernel and an amd64 Alpine rootfs;
`flame preflight` fails on any other host and `flame-agent` refuses to start on one.

What stays general, because it costs nothing and keeps placement honest: manifests are
keyed by architecture, jobs may name `arch: any` or `amd64`, nodes report their
architecture at registration, and a claim checks it (I6). A pin to any other architecture
is refused at submit.

## 10. Decided by this plan

| # | Decision | Reason in one line |
|---|---|---|
| D1 | Work is a batch job: one command, one fresh microVM, files in, files out. | The smallest model that exercises everything Nick listed. |
| D2 | At-least-once execution, one committed result enforced by create-if-absent on `result.json`. | The store checks the token; no clock or lease has to be trusted. |
| D3 | Intent in Postgres, commit in the bucket, confirm in Postgres; Postgres is rebuildable. | The bucket alone makes a fact true; the intent orders deciders and makes interrupted steps findable. |
| D4 | Membership, leases and the queue live in Postgres, not the bucket. | Heartbeat-rate data exceeds what conditional writes on one object sustain. |
| D5 | Agents pull; nothing dials a node. | Dynamic membership and NAT'd nodes work with no network setup. |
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
| D22 | Destructive GC runs only with `flamed` stopped; `flame gc` reports. *Amended 2026-12-25 by D34: the offline form stays; an online form is added that does not rest on a grace period.* | A grace period cannot make concurrent GC safe. |
| D23 | Placement is oldest-first per node, stopping at the first job that does not fit. | Makes the progress guarantee true. |
| D24 | No simulation is added for power loss, though Nick allowed it. A node trusts nothing on its disk after a restart (I15), and a cut is tested by freezing and killing the node's cgroup (slice 9). | A test over any bytes on disk is stronger than a simulated crash model, and holds on storage that breaks the model. |
| D25 | *Withdrawn 2026-12-23 by D26.* | The leg it served was removed. |
| D26 | **ARM support removed (Nick, 2026-12-23).** The platform is x86_64 only: no arm64 builds, guest images, pins, demo legs, emulator profile or hardware runbook. | No suitable ARM hardware is expected: the Pi 3 cluster lacks the interrupt controller (GIC) Firecracker requires, a replacement cluster is uncertain and possibly never coming, and Apple Silicon cannot run these KVM guests. ARM support was dead weight, not a pending feature. This row is the record; git history keeps the rest. |

## 11. Nick's call

1. **Is batch the right meaning of "work"?** If the real target is long-running services or
   interactive agent sandboxes, D1 and D7 change and so does half the plan.
2. **Will jobs need network access** (package installs, API calls)? D7 says no for now.
3. **Which document is "the object-storage-as-infrastructure book"?** This plan used the
   2026-11-15 research in agentic-platforms-ideas (section 0). Point to the right one if
   that is wrong.
4. **Power-pull tests.** *Settled.* Not for now (Nick, 2026-12-22). Nick also allowed
   simulation for this class of test if Fable judged it worth adding. **Fable's decision:
   no simulation (D24).** A power cut is tested by slice 9 with real processes and a real
   filesystem, and the one new rule it needs, that a node trusts nothing on its disk after
   a restart (I15), is checked over arbitrary bytes, which a simulated disk would only
   approximate; section 7, "Power loss", has the full reasoning. The hardware part of this
   question is closed by D26.
5. *Withdrawn by D26.* (It asked whether an emulator could be installed on vm-1 for a
   second architecture's guest leg; Fable said yes as D25, and D26 removed the leg.)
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
| S7 | Accepted; withdrawn by D26 | 9 |
| S8 | Accepted; by signed URLs, from slice 2 | 3.1, 4.2, D20 |
| S9 | Accepted; multipart is not used, so not probed | 2.3, slice 2 |
| S10 | Accepted | 8 |
| S11 | Accepted | 7 (layer 3) |
| S12 | Accepted | 7, every slice's oracle |
| S13 | Accepted | 2.5, 5 |
| N1 | Accepted | I9 |
| N2 | Accepted; priority removed from v1 | 2.1, 3.2 |
| N3 | Accepted | 4, slice 0, 9 |

## 13. Completeness program: rulings of 2026-12-25

Nick commissioned the completeness survey's "needed" items (N1–N6, plus CI and C4
diagrams) on 2026-12-25 and delegated the open planner questions and the plan changes
they need to Fable. This section is the record of those rulings. Each chunk that builds
one edits the sections above to match, in the same commit as the code; where this section
and an earlier section disagree before that chunk lands, this section is the newer text.
Questions 1 and 2 of section 11 keep the plan's answers (batch work; no guest network).

### 13.1 Contract questions (survey item N5)

| # | Ruling | Reason |
|---|---|---|
| D27 | **A drain of a `LOST` node is remembered.** `Drain` of an `ACTIVE` node is as before; of a `DRAINING` or `LEFT` node it is an idempotent no-op; of a `LOST` node it records `drain_requested` on the node row, and the next Register of that node starts it `DRAINING` (the agent then drains and deregisters as for any drain). An unknown node is 404. The reply names the state the node was found in and whether the drain is pending, and the CLI says so. `evict` stays the immediate override. | The operator asked for the node to leave. Refusing makes them poll for its return; forgetting (today) reports a success that never happens. |
| D28 | **Release of an attempt whose lease has expired is not a release.** `Release` abandons only an attempt with `lease_expires_at > now`; otherwise the attempt goes through the loss path and is charged as `LOST`, whether or not the reaper has swept it. | Section 2.3: the server's clock alone decides whether a grant is still live. The reaper's tick must not decide between charged and uncharged for the same history. |
| D29 | **Lock order is job, then attempt, everywhere**, including Heartbeat. | One order; the retried deadlock goes away. |
| D30 | **A late failure report for an attempt already `LOST` leaves it `LOST`.** `FinishAttempt` records the reported reason and exit code as detail only; state and charge do not change (section 2.2 has no `LOST → FAILED` edge and gains none). | Charged once either way; the lifecycle stays as drawn. |
| D31 | **Error kind `auth`** is added to section 2.5: a missing or wrong API or join token is `401` with `kind: "auth"`, `code: "unauthorized"`, not retryable. | A script must tell a bad token from a bad request. |
| D32 | **Attempt failure reasons say what failed.** `stage_timeout` and `collect_timeout` mean the budget ran out and nothing else. A stage or collect step that fails for another reason before its budget ends is `FAILED` `stage_failed` or `collect_failed`, charged the same. A 412 on an agent's own PUT is followed by a `HEAD`: same size is done, a different size fails the attempt `artifact_conflict` (the row section 2.3 already has). `/work/out` holding a link or special file is committed by the guest as a record with the new `invalid` flag and no payload, and classified `FAILED` `output_invalid` (section 4.1, row 5), not `guest_crashed`. The flag is an addition to the commit record's flag field: a reader that meets a flag it does not know already rejects the record as `output_invalid`, so the format version and `init_contract` do not change. | Each was a label that named the wrong cause. |

Also ruled, each a line:

- `Complete`'s `recorded` flag is informational: true when the job has a decision once the
  call returns. Agents do not branch on it. Today's behaviour stands.
- `flame job cancel` resends on an infrastructure error, as submit does (built with N6).
- `flame preflight` may print `INFO` rows; they carry facts, are not checks and do not
  enter the verdict (slice 0's oracle).
- `demo-s4`'s "kill during upload" is the crash point `agent.before_outcome`. A SIGKILL
  timed inside a held transfer is not built.
- `POST /v1/blobs/uploads` returning a signed GET for a stored digest stands.
- The rebuild ruling's mention of Redpanda: no such component exists or is planned here;
  the operating note reads "the object store" and keeps Nick's words as a quotation.
- The disk gate subtracts drives already staged (section 4, step 3, as written). The
  session file is written before Register, and Register ignores a `supersedes` that names
  no live session. `/v1/nodes` paginates; the node rows of `/v1/status` and the listing of
  `GET /v1/gc` are bounded at 500 with a `truncated` flag. `cobra` moves to its current
  release.
- Left out on purpose (test depth, survey section 3): more I10 fates, an HTTP body fuzz
  target, a model-store contract suite, streaming extract in the CLI.

### 13.2 Installable control plane and node (N2), and the cluster leg (N1)

| # | Ruling | Reason |
|---|---|---|
| D35 | **Flamethrower installs its own Firecracker.** A node bootstrap script installs the pinned Firecracker and jailer release and the guest kernel under `/opt/flamethrower`, each checked against `images/pins.env`, which is shipped with the release artifacts so `preflight` needs no checkout. `/opt/lab-firecracker` on vm-1 stays what the tests and demos use and is still never modified; the pins are the same. | A node must be installable without another project's unmerged branch. |
| D36 | **The jailer is on by default.** `flame-agent` runs every VMM under the jailer unless told `--jailer=off` (or the environment equivalent), and refuses to start when the jailer is on and it cannot be used (not root, binary missing). Tests and demos that mean to run unjailed say so. Cache entries are readable by the jail's user so a jailed attempt links its kernel and rootfs instead of copying them. | Safe by default; the copy was the cost of leaving it on. |
| D37 | **No tokens, no service.** `flamed serve` refuses to start with an empty API or join token unless `--dev-no-auth` is given; `flame-agent` likewise without a join token. | An unauthenticated control plane should be asked for, not defaulted to. |
| D38 | **Versions are visible and the protocol is checked.** Every binary answers `--version` (version, commit, protocol number). Register carries the agent's version and protocol number; `flamed` records the version (shown by `flame node ls` and `/v1/status`) and refuses a different protocol number with `409 protocol_mismatch`. The protocol number is 1 and rises only when an agent and a `flamed` on either side of the change cannot work together. | A mixed cluster can be seen; an incompatible one is refused. |
| D39 | **Two supported layouts for the control plane.** `flamed` runs under a systemd unit that restarts it (it exits on losing its advisory lock, by design) and migrates before serving: a system unit, and a user unit (`systemctl --user`, with lingering) for a host where the operator has no root. Postgres and SeaweedFS run from a production Compose file with credentials from an environment file, explicit bind addresses and persistent volumes. The runbook holds the procedures: install, upgrade, database lost, store full, lock lost, retention and GC. | The lab host gives its user Docker and a user systemd, not root. |
| D40 | **The cluster leg (N1) runs with the control plane on nickstradlab and agents on vm-1** (Nick, 2026-12-25: those are the two hosts). nickstradlab's user has no root and is not in the `kvm` group, so it cannot run an agent without a change only Nick can make (`sudo usermod -aG kvm nick`, then the node install as root); it has Docker, a user systemd with lingering, 12 cores and 47 GiB free, which is what Postgres and the store want. vm-1 has root and KVM, which is what agents want. Everything crosses the tailnet: the advertised URL and the advertised S3 endpoint are nickstradlab's tailnet address. An agent on nickstradlab is a staged leg, named in the harness as `PENDING`. | Each machine does what its access allows; nothing on the lab is changed beyond what joining needs. |

### 13.3 Retention and online collection (N3)

**D33 — terminal jobs expire.** `FLAME_JOB_RETENTION` (a duration; `0`, the default,
keeps everything forever; otherwise at least one hour) is the age, counted from
`decided_at`, after which a terminal job is removed entirely: its spec, its result, its
attempts' files, its row, its attempt rows and its events.

- The order is fixed and is the commit rule run backwards. Intent: the row is marked
  expiring in one transaction. Then the bucket: **`spec.json` first**, then everything
  under `attempts/`, then `result.json` last. Then the row is deleted. A crash at any
  point leaves a state the next sweep finishes.
- Rebuild never resurrects an expiring job: a `jobs/<id>/` prefix with no `spec.json` is
  debris, whatever else it holds. Rebuild skips it, the audit reports it, and both GC forms
  delete it. Because the spec goes first, a job whose expiry was interrupted can only be
  finished off, never rerun.
- An expired `job_id` cannot come back as a new job. With retention on, a submit that
  would **create** a job is refused (`400 job_id_too_old`) when the time inside its
  UUIDv7 is older than `FLAME_JOB_ID_MAX_AGE` (default 24 h) or more than five minutes
  ahead of `flamed`'s clock; `flamed` refuses to start unless retention is at least twice
  that age. A resend of a job that still exists is answered as always. So "one job per
  submission" holds: by the time a job can have expired, its ID is too old to create one.
- The guarantee in section 1 is restated: the result never changes **while it exists**,
  and it exists for at least the retention age after the decision.
- Expiry runs in the reaper, in bounded batches, while `flamed` serves. It needs no
  exclusion: nothing writes a terminal job's spec or result, and a late upload under its
  `attempts/` (possible for one signed-URL lifetime) only leaves debris for GC.
- `FLAME_NODE_RETENTION` (default 7 days, `0` keeps): the reaper deletes `LEFT` and `LOST`
  node rows, with their ended sessions, once they have been in that state that long and no
  attempt row names them.

**D34 — online garbage collection.** `flamed` collects garbage while it serves, on
request (`flame gc run`, `POST /v1/gc/runs`) and on `FLAME_GC_INTERVAL` when set. Offline
`flamed gc --delete` stays as it is. What makes the online form safe is not a grace
period: it is that there is one `flamed` (D12), every reference to a blob is created by
`flamed` (a spec or a manifest), and a blob is condemned in Postgres before it is deleted.

- **Attempt files.** Deletable: the files of an attempt that is not kept (kept = the
  winner, or the final charged attempt of a job that failed, which the result names; see
  D41), for a job terminal for longer than the signed-URL lifetime; attempt prefixes of an
  earlier epoch, once this epoch is older than the signed-URL lifetime; prefixes with no
  spec. `flamed` signs no upload URL for an attempt that is closed or whose job is
  terminal. A write that still lands late creates debris nothing reads, collected next run.
- **Blobs.** Candidates are blobs unreachable from every manifest and every spec, and
  older than `FLAME_GC_MIN_BLOB_AGE` (default 24 h, so an upload is not collected before
  its submit; a convenience, not the safety argument). Then, in order: (1) one transaction
  writes the candidates to a `gc_condemned` table; (2) GC waits until every
  reference-creating request that began before that commit has ended (`flamed` counts
  them: submit from its blob check to its spec write, a tag write from its check to its
  write); (3) it recomputes reachability for the condemned digests against every spec
  accepted and every manifest written since the mark began, and reprieves any now
  reachable; (4) it deletes the rest; (5) it removes the rows. While a digest is
  condemned, a submit or tag write naming it and an upload request for it are refused
  with a retryable `409 blob_being_collected`; the CLI retries, uploading again if the
  blob is gone. A `flamed` that starts finds no run in progress (one run at a time, under
  its own advisory lock) and clears the table, which is always safe: it only makes blobs
  usable again.
- Properties owed: the old-blob race (a submit reuses a blob GC has marked) as a
  concurrent family held at barriers on both sides of the condemn commit and of the
  delete, passing only if the accepted job's blobs all exist afterwards; expiry against
  resubmit of the same ID; rebuild after an interrupted expiry at each step.

**D41 — a failed result says why and where.** `result.json` for a `FAILED` job names its
final charged attempt (`final_attempt_id`), that attempt's reason and exit code, next to
the job-level reason (`attempts_exhausted`, `dispatch_limit`). GC and retention treat that
attempt's files as kept, like a winner's, so a failed job's last log and output stay
readable. The field is additive; results written before it are read as before.

### 13.4 Images (N4), the CLI (N6), CI and diagrams

- **N4.** `flame image build` turns a root filesystem (a directory, a tar, or an OCI image
  exported by `docker export` or read from an OCI layout) into an ext4 image with
  `flame-init` injected, sized to fit, built with `mkfs.ext4 -d` and never executing guest
  code; `--push` pushes it. `flame image ls` lists names and tags (`GET /v1/images`,
  paginated). `docs/knowledge/guest-contract.md` is the contract; nothing in it changes.
- **N6.** Exit codes: `wait`, `result` and `submit --wait` exit 0 only for `SUCCEEDED`;
  `FAILED` is 1, `CANCELLED` is 3, a timeout of the wait itself is 4, usage and
  infrastructure errors keep their codes. A job that is not terminal yet is
  `409 not_terminal`, not `not_found`. `job ls --state`; `job logs --attempt` and
  `job result --attempt` reach any attempt whose files exist; `node` commands accept a
  unique ID prefix or the node name; `submit --wait` waits until the job is terminal unless
  `--wait-timeout` is given; `node drain --wait` returns when the node has left.
- **CI.** One GitHub Actions workflow runs `agent_work/scripts/gate.sh` on pushes to
  `main` and on pull requests. No matrix.
- **Diagrams.** `docs/diagram/` holds C4 diagrams (context, container, component where it
  earns its place) drawn from the code. AGENTS.md makes keeping them current a standing
  rule.
