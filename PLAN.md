# Flamethrower — plan v1

Author: Fable 5.2 (planning seat), 2026-12-23. Status: **v1, awaiting Astra's critique**;
Fable revises and has last say (Nick's ruling). Companion documents:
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
| vm-1 has usable KVM. | `/dev/kvm` is readable and writable by root; CPU flags include `vmx`; `kvm_intel` nested = `Y`. A Firecracker v1.17.0 microVM booted from `/var/lib/firecracker/{vmlinux.bin,hello-rootfs.ext4}` with `--no-api --config-file` and reached the Alpine login prompt. Reproduce: `agent_work/scripts/kvm-smoke.sh`. |
| vm-1 is small. | 4 shared vCPUs, 7 GiB RAM, 27 GiB free disk (84% used). x86_64, host kernel 6.8. |
| The installed guest kernel is too old to build on. | `vmlinux.bin` is Linux 4.14.174. Firecracker validates guest kernels 5.10, 6.1 and 6.18 only (docs/kernel-policy.md, fetched 2026-12-23). It boots, but slice 1 replaces it. |
| Firecracker validates 4K-page hosts only. | Same document: every supported host row is "4K". Matters for the Pis (section 9). |
| The Firecracker Go SDK is stale. | Latest tag of `github.com/firecracker-microvm/firecracker-go-sdk` is v1.0.0, dated 2022-08-31. The machine's knowledge store records one SDK-driven boot against v1.17.0 (2026-09-18), but the example it names (`/root/Software/agent-handler`) is gone. Treated as a risk, not as settled (section 6.1). |
| SeaweedFS conditional writes behave like S3's. | walfleet probe, 2026-11-20 (`/root/Software/walfleet/agent_work/probes/seaweedfs-s3/RESULT.md`): `If-None-Match: *` and `If-Match` return 412 correctly, exactly one winner in every concurrent round, with aws-sdk-go-v2. Not tested there: separate hosts, server restart mid-request. |
| Ports 5432, 8333 and 18333 on vm-1 belong to other projects. | `docker ps`. Flamethrower's compose file uses its own ports. |
| The Pi cluster is down. | `tailscale status`: pi-01..pi-04 offline. Models, RAM, OS and page size are unknown to this plan. |
| The object-storage reference. | The kb has no entry titled as a book analysis. The closest material, and what this plan uses, is Fable's 2026-11-15 research in `/root/Software/agentic-platforms-ideas/OBJECT-STORAGE.md` with `evidence/os-*.md`, plus the object-store and walfleet projects. If Nick meant a different document, section 11 asks. |

## 1. Scope

In scope for this plan: batch work. A unit of work is a command that runs once inside a fresh
microVM with some input files, ends, and leaves an exit code, output files and a log.

Out of scope until Nick asks for it: long-running services, guest network access, warm
starts from snapshots, workflows (jobs that depend on jobs), more than one control-plane
process, and running code from people Nick does not trust.

### The guarantee

- **At-least-once execution.** A job may run more than once (a node vanished, a lease
  expired). Work must tolerate that.
- **Exactly one committed result.** However many attempts run, a job gets one terminal
  record, and it never changes. The object store enforces this, not a clock.
- **No accepted job is lost.** Once submit returns, the job reaches a terminal state as
  long as some eligible node stays up.

## 2. Architecture

```
                 flame (CLI)
                     │ HTTP/JSON
                     ▼
   ┌──────────────────────────────┐        ┌────────────────────┐
   │ flamed  (control plane)      │───────▶│ Postgres           │
   │ submit · claim · heartbeat   │  pgx   │ live + cached data │
   │ complete · reaper · members  │        └────────────────────┘
   └──────────────────────────────┘
        ▲ HTTP/JSON (agent dials)    ╲
        │                             ╲ S3 API
   ┌────┴──────────────────┐           ▼
   │ flame-agent (per node)│──────▶ ┌────────────────────────────┐
   │ claim loop · blob     │  S3    │ Object store (one bucket)  │
   │ cache · VM runner     │        │ blobs, specs, outcomes,    │
   └────┬──────────────────┘        │ results, logs              │
        │ Firecracker               └────────────────────────────┘
        ▼
   microVM: kernel + read-only rootfs + flame-init
            input drive (read-only) · output drive (writable) · no network
```

Four binaries, one Go module (`github.com/nickstrad/flamethrower`):

- **`flamed`** — the control plane. Holds no state of its own: everything is in the
  bucket or Postgres, so it can be killed and restarted at any point. One instance in v1.
- **`flame-agent`** — one per node. Registers, pulls work, runs each attempt in a microVM,
  uploads what it produced, reports. It opens connections; nothing ever dials it.
- **`flame`** — the CLI: submit, list, logs, results, node list, drain, image push.
- **`flame-init`** — a small static binary that is PID 1 inside the guest. Unpacks the
  input, runs the command, packs the output, powers off.

### 2.1 What a unit of work is

A **job** is an immutable spec:

```json
{
  "version": 1,
  "job_id": "0193e5a2c7b47d0e8f3a1b2c3d4e5f60",
  "image": {"name": "alpine-base", "tag": "v1",
            "amd64": {"kernel": "sha256:…", "rootfs": "sha256:…", "boot_args": "…"},
            "arm64": {"kernel": "sha256:…", "rootfs": "sha256:…", "boot_args": "…"}},
  "command": ["/bin/sh", "-c", "sha256sum /work/in/data.bin > /work/out/sum.txt"],
  "env": {"K": "V"},
  "inputs": [{"name": "data.bin", "digest": "sha256:…", "size": 1048576}],
  "resources": {"vcpus": 1, "mem_mib": 128, "output_mib": 64},
  "timeout_s": 300,
  "max_attempts": 3,
  "arch": "any",
  "idempotency_key": "client-chosen, optional"
}
```

The image tag is resolved to digests at submit time and pinned in the spec, so moving a tag
later never changes a job that was already accepted. `job_id` is a UUIDv7 written as 32 hex
characters: time-ordered, fixed length, and free of `-`, which SeaweedFS lists out of byte
order next to `/` (walfleet probe).

An **attempt** is one execution of a job on one node in one fresh microVM. Attempts are
numbered 1, 2, 3… per job.

### 2.2 Lifecycles

Job:

```
PENDING ──claim──▶ RUNNING ──result committed──▶ SUCCEEDED | FAILED
   ▲                  │
   └── attempt lost / failed / abandoned, attempts remain
PENDING | RUNNING ──cancel──▶ CANCELLING ──▶ CANCELLED
```

`SUCCEEDED`, `FAILED` and `CANCELLED` are terminal and absorbing. A job is `FAILED` when an
attempt fails and no attempts remain, or when the spec cannot run at all (bad image).

Attempt:

```
LEASED ──VM booted──▶ RUNNING ──▶ SUCCEEDED | FAILED | TIMED_OUT | CANCELLED
LEASED | RUNNING ──lease expired / node lost──▶ LOST        (counts against max_attempts)
LEASED | RUNNING ──node drained, gave it back──▶ ABANDONED  (does not count)
```

`LOST` counts against `max_attempts` so that a job which kills its node cannot loop
forever. `ABANDONED` does not count, because the node chose to hand the work back.

### 2.3 The commit rule: bucket first, Postgres second

Every durable step writes the bucket before Postgres, and every bucket write that decides
something is conditional (`If-None-Match: *`, create-if-absent).

- **Submit.** The CLI uploads input blobs. `flamed` checks they exist, writes
  `jobs/<id>/spec.json` create-if-absent, then inserts the `jobs` row. A crash in between
  leaves a spec with no row; the reconciler (slice 7) inserts it.
- **Finish.** The agent uploads the attempt's outputs and log, then writes
  `attempts/<n>/outcome.json` create-if-absent, then calls `Complete`. `flamed` writes
  `jobs/<id>/result.json` create-if-absent, naming the winning attempt, then updates the
  rows. A crash in between leaves a result with a non-terminal row; `flamed` repairs the row
  the next time it touches the job, and the reconciler sweeps the rest.
- **A job is terminal if and only if `result.json` exists.** Failure and cancellation write
  it too. Postgres only repeats what the bucket says.

Two known traps, handled in one place (`internal/objstore`):

- A conditional write whose response was lost and then retried by the SDK returns 412 to
  the writer that actually won. So a 412 is never read as "I lost": the caller re-reads the
  object and compares its content to what it tried to write.
- A store that silently ignores preconditions would let two results exist. The contract
  suite in slice 2 runs against the real store and fails loudly if it does.

**Late results.** If an attempt was declared `LOST` but its node did finish and its
`outcome.json` says success, `Complete` is accepted while the job is not terminal: the
first success to reach `result.json` wins and any other live attempt is cancelled. A late
failure is ignored; that attempt was already counted.

### 2.4 Membership: joining, leaving, vanishing

Membership is live data with a heartbeat every two seconds. That is the wrong shape for an
object store (one conditional write per object in flight, single-digit commits per second
on S3 Standard, a PUT billed per beat), so it lives in Postgres.

- **Join.** The agent calls `Register` with its name, architecture, capacity (vCPUs, memory,
  VM slots), Firecracker version and a shared join token. `flamed` upserts the node and
  increments its **incarnation**, a number that goes up every time the same node registers.
  Every later call from the agent carries the incarnation.
- **Stay.** `Heartbeat` every 2 s carries the attempts the node is running. One transaction
  updates `last_heartbeat_at` and extends those attempts' leases. The reply lists attempts
  to kill (cancelled, or superseded by a committed result).
- **Pull work.** `Claim` says "I have this much free"; `flamed` hands back the oldest
  pending jobs that fit and match the node's architecture, taken with
  `FOR UPDATE SKIP LOCKED`. Placement is whatever asks first. Only `ACTIVE` nodes get work.
- **Leave gracefully.** SIGTERM or `flame node drain` moves the node to `DRAINING`: no new
  claims; running attempts get until the drain deadline; any still running are killed and
  handed back with `Release` (`ABANDONED`, job back to `PENDING` at once). Then `Deregister`
  → `LEFT`.
- **Vanish.** No heartbeat for `node_ttl` (10 s): the reaper marks the node `LOST`, its live
  attempts `LOST`, and each job goes back to `PENDING` if attempts remain, else `FAILED`
  (result written first).
- **Come back.** A restarted agent finds leftover attempt directories, kills any
  Firecracker process still recorded there (by exact PID from its pid file, after checking
  `/proc/<pid>/exe` and `cwd`), cleans up and registers again with a new incarnation. An
  agent that was only cut off sends its old incarnation, gets `409 fenced`, kills its VMs
  and registers again.
- **Self-fencing.** An agent that has had no heartbeat accepted for 8 s (less than
  `node_ttl`) kills its VMs on its own, measured with its monotonic timer. This only
  shortens the time two attempts overlap. Correctness never depends on it: the single
  result comes from the conditional write.

Only `flamed`'s clock decides expiry. It is passed into every query as a parameter (no
`now()` in SQL), so tests set the time and a second `flamed` could later share one source.

Defaults (all configurable): heartbeat 2 s, self-fence 8 s, node TTL 10 s, reaper tick 1 s,
claim long-poll 20 s, drain deadline 60 s.

## 3. Storage split

### 3.1 Object storage — the durable record

One bucket, key prefixes (SeaweedFS grows volumes per bucket; the walfleet probe hit that
limit at three buckets). Every object is immutable except image tags.

```
blobs/sha256/<aa>/<64-hex>                 content-addressed, immutable: kernels, rootfs
                                           images, job input files. <aa> = first two hex.
images/<name>/<tag>.json                   image manifest: per-arch kernel and rootfs
                                           digests, boot args, init contract version.
                                           The one mutable kind: replaced with If-Match.
jobs/<job_id>/spec.json                    the job as accepted. Create-if-absent.
jobs/<job_id>/attempts/<n>/outcome.json    what attempt n did: node, exit code, reason,
                                           timings, list of output files with digests.
                                           Create-if-absent.
jobs/<job_id>/attempts/<n>/output/<path>   output files of attempt n.
jobs/<job_id>/attempts/<n>/log/<seq>.log   console log segments, numbered from 000001,
                                           each written once.
jobs/<job_id>/result.json                  the terminal record: state, reason, winning
                                           attempt. Create-if-absent. Exists ⇔ terminal.
```

`<n>` and `<seq>` are zero-padded so listings sort. Why these belong here: they are large or
must outlive every process, they are written once, and the two that decide something
(`spec.json`, `result.json`) need exactly the create-if-absent primitive the store gives.

### 3.2 Postgres — live and cached data

Only `flamed` talks to Postgres.

| Table | What it is for | If lost |
|---|---|---|
| `nodes` | Membership: name, arch, incarnation, state (`ACTIVE`/`DRAINING`/`LOST`/`LEFT`), capacity, versions, `last_heartbeat_at`. Live data. | Nodes register again. |
| `jobs` | The queue and index: state, priority, arch, resources, `attempts_started`, `max_attempts`, idempotency key (unique), timestamps, winning attempt. A cache of `spec.json` and `result.json` plus the live state between them. | Rebuilt from the bucket. |
| `attempts` | One row per attempt: job, number, node, node incarnation, state, `lease_expires_at`, timings, exit code, reason. The lease lives here. | Finished attempts rebuilt from `outcome.json`; running ones are forgotten and their jobs rerun. |
| `job_events` | Append-only record of every transition (who, when, from, to, why). Feeds `flame job history`, the harness timelines and test oracles. Bounded retention. | Lost; it is a debugging aid. |
| `node_blobs` (slice 7) | Which node has which blobs cached, for cache-aware claims. Pure cache. | Refilled by heartbeats. |
| `goose_db_version` | Migration bookkeeping. | Recreated by migrating. |

The test of the split, built as slice 7: drop the database, run `flamed rebuild`, and every
terminal job is back exactly, every unfinished job is `PENDING`, and nothing accepted is
missing. What is honestly lost: running attempts (they rerun) and the count of attempts
that left nothing in the bucket (a job may get extra retries).

## 4. Firecracker lifecycle per attempt

1. **Claim.** The agent receives the spec with digests for its architecture.
2. **Fetch.** Kernel, rootfs and inputs come from `blobs/` into a local cache keyed by
   digest, verified by SHA-256 on download. The cache has a size cap and evicts least
   recently used; vm-1 has 27 GiB free and Pi SD cards are slow, so the cap is a config
   value with a small default.
3. **Stage.** A per-attempt directory holds: an **input drive**, a file containing a tar
   stream of the inputs and a `job.json` (command, env); an **output drive**, a zero-filled
   sparse file of `output_mib`; the API socket; a pid file.
4. **Boot.** Firecracker starts with the kernel, the rootfs attached **read-only** and
   shared by every VM using that image, the two extra drives, `vcpus`, `mem_mib`, and
   `init=/sbin/flame-init` on the kernel command line. No network device.
5. **Run.** `flame-init` mounts `/proc`, `/sys`, `/dev` and a tmpfs at `/work`, reads the
   tar stream from the input drive into `/work/in`, runs the command with console output on
   the serial port, writes a tar stream to the output drive (first entry `exit.json`, then
   `/work/out`), syncs and powers the VM off.
6. **Watch.** The agent copies the serial console to log segments and uploads them as they
   fill. It kills the VM (its own child, by PID) on timeout, on cancel, or on self-fence.
7. **Collect.** The agent reads the output drive as a tar stream with size and count
   limits, uploads the files, then `outcome.json`, then calls `Complete`.
8. **Clean.** The attempt directory is removed whether or not the run succeeded.

How the agent classifies an attempt: `exit.json` present with code 0 → `SUCCEEDED`; present
with another code → `FAILED`; VM killed at the deadline → `TIMED_OUT`; VM exited with no
readable `exit.json` → `FAILED` (reason `guest_crashed`); output did not fit →
`FAILED` (reason `output_too_large`).

**Why tar on a raw block device.** Building and reading ext4 images needs `mkfs`, loop
mounts and root, and differs by host. A tar stream written straight to the device needs
none of that: the host side is `archive/tar` in pure Go, identical on x86 and ARM, and the
guest side is the same package in `flame-init`. The cost: no random access, and outputs are
bounded by the drive size. This is one of the decisions Astra is asked to attack.

**The jailer** (chroot, cgroups, dropped privileges) arrives in slice 8. Until then
Firecracker runs as a plain child of the agent and the cluster runs only Nick's own work.

### 4.1 Networking assumptions (all of them)

1. The agent and the CLI reach `flamed` at one HTTP address. For the Pis that is vm-1's
   tailnet address.
2. The agent and the CLI reach the object store's S3 endpoint directly.
3. Only `flamed` reaches Postgres.
4. Nodes accept no inbound connections. Tailscale, NAT and firewalls need no changes.
5. Guests have no network. Data goes in and out on block devices; logs go out on the
   serial console.
6. No TLS inside the tailnet in v1 (WireGuard already encrypts it). Agents present a shared
   join token; the CLI presents an API token.

## 5. Libraries

Nick's direction: lean on proven libraries. Each sits behind an interface the project owns,
in one adapter package, so the core can be tested without it and replaced without a rewrite.

| Need | Library | Where it is allowed |
|---|---|---|
| Postgres | `github.com/jackc/pgx/v5` (+ `pgxpool`), v5.13 | `internal/pgstore` |
| SQL → Go | `sqlc` (code generator, build-time only) | generates into `internal/pgstore` |
| Migrations | `github.com/pressly/goose/v3`, embedded SQL files | `internal/pgstore` |
| Object store | `github.com/aws/aws-sdk-go-v2/service/s3` (typed `IfNoneMatch`/`IfMatch`; chosen over minio-go in the walfleet probe) | `internal/objstore` |
| Firecracker | `github.com/firecracker-microvm/firecracker-go-sdk`, subject to the slice 0 probe | `internal/vmm/firecracker` |
| Property tests | `pgregory.net/rapid` v1.3.0 | `*_test.go` only |
| Test diffs | `github.com/google/go-cmp` | `*_test.go` only |
| CLI | `github.com/spf13/cobra` | `internal/cli`, `cmd/` |
| IDs | `github.com/google/uuid` (UUIDv7) | `internal/domain` (the one exception to stdlib-only there) |
| Concurrency | `golang.org/x/sync` (`errgroup`, `semaphore`) | anywhere outside `internal/domain` |
| Retry | `github.com/cenkalti/backoff/v5` | adapters and `internal/agent` |
| Logs | `log/slog` (standard library) | everywhere, injected |
| HTTP | `net/http` (standard library, Go 1.22 route patterns) | `internal/httpapi` |

Local services, by Docker Compose: `postgres:17` and `chrislusf/seaweedfs:4.48`, the images
already in use on vm-1, on Flamethrower's own ports.

Deliberately not used: an ORM; a message broker (Postgres is the queue); a gossip or
consensus library (Postgres is the membership table); gRPC (section 10, D6);
testcontainers (Compose plus environment-gated tests is the house pattern and adds no
dependency tree).

## 6. Risks

### 6.1 The Go SDK might not drive Firecracker 1.17 on both architectures

The SDK's last tag is from 2022 and it pulls in CNI networking code that this design does
not use. Slice 0 boots a VM through the SDK on vm-1 and records the result. **Fallback,
already proven by hand today:** a small launcher behind the same `vmm.Runner` interface
that writes a Firecracker JSON config and starts `firecracker --no-api --config-file`. It
needs no SDK and no API socket. If the SDK fails the probe on x86 now, or on ARM when the
Pis return, the launcher becomes the implementation and Nick is told.

### 6.2 vm-1 without KVM

Not the case today (section 0). If it ever becomes the case, or for an agent running in a
sandbox that hides `/dev/kvm`: the **process runner**, a second `vmm.Runner` that runs the
command as a host process in a temporary directory using the same input and output tar
streams. It isolates nothing and says so in every log line. It exists anyway, because it
lets control-plane tests run thousands of attempts without booting anything. Every slice
except the Firecracker parts of 1 and 5 can proceed on it; those parts would move to the
Pis or another KVM host.

### 6.3 Others

- **vm-1 capacity.** Four shared vCPUs. Demos use 128 MiB single-vCPU guests and at most
  four at once; real-VM tests run serialized.
- **Duplicate execution surprises a user.** Stated in the guarantee, in `flame job submit`
  help, and visible in `flame job history`.
- **Pull-based first-fit can starve a large job** behind a stream of small ones. Accepted
  for v1; `job_events` records wait time so it is visible. Ageing is a later change to one
  query.
- **Conditional-write behaviour differs by store** (Azure returns 409, GCS ignores
  `If-Match`). The slice 2 contract suite is the gate for any store.
- **Agents hold bucket credentials.** Fine on a private tailnet. Scoped or presigned access
  is slice 8.

## 7. Testing approach

Property-driven development with `pgregory.net/rapid`. **No deterministic simulation
testing**: no simulated network, no virtual scheduler, no simulation engine. Tests drive
the real code through its real interfaces.

Three layers, each written before or with the code it pins:

1. **Pure properties** on `internal/domain` and `internal/guestio`: round trips, state
   machine laws, parsers that never panic.
2. **Stateful model properties** (`rapid` state machines): a short, obviously correct
   in-memory model next to the real component. Rapid generates action sequences; after
   every action the real component and the model must agree and every invariant must hold.
   The real component is the real code against **real Postgres** and either the in-memory
   object store or SeaweedFS. The only injected thing is the clock, an ordinary interface.
3. **Contract suites**: one set of tests run against every implementation of an interface
   (in-memory and S3 object stores; process and Firecracker runners), so the fakes used in
   layer 2 are known to behave like the real things.

On top, each slice ships a **harness**: a `make demo-sN` target that runs the real binaries
and prints what happened, ending in a `VERDICT: PASS|FAIL` line computed from the bucket
and the database, not from the harness's own expectations. Harnesses are how Nick sees the
platform grow; properties are how regressions are caught.

The invariants, named once and referenced by slice:

| # | Invariant |
|---|---|
| I1 | Job and attempt states only move along the edges in section 2.2; terminal states never change. |
| I2 | A job has at most one live attempt (`LEASED` or `RUNNING`) in Postgres. |
| I3 | Attempt numbers per job are 1..k with no gaps; counted attempts ≤ `max_attempts`. |
| I4 | A job has at most one `result.json`, its content never changes, and the row is terminal only if it exists. |
| I5 | After faults stop and one eligible node stays up, every accepted job becomes terminal within a bounded number of steps. |
| I6 | Work is only leased to `ACTIVE` nodes of a matching architecture, and a node's leased resources never exceed its capacity. |
| I7 | A call carrying a stale incarnation changes nothing, except a `Complete` whose `outcome.json` exists (late results, section 2.3). |
| I8 | Submit, Register, Heartbeat, Complete and Release are idempotent; duplicates and replays change nothing. |
| I9 | Encoders and decoders round-trip (spec, outcome, result, keys, tar streams); decoders return errors on arbitrary bytes and never panic or exceed their limits. |
| I10 | Rebuilding Postgres from the bucket reproduces terminal jobs exactly and loses no accepted job. |

## 8. Vertical slices

Each slice lands working end to end, with its harness and properties, before the next
starts. Every slice also updates `STATE.md`, `agent_work/` and the README demo table.

### Slice 0 — Ground truth and skeleton

- **Demonstrable:** `make preflight` on vm-1 prints a report: KVM usable, Firecracker
  version, a microVM booted through the Go SDK (or the SDK failed and the launcher
  booted), Postgres reachable, SeaweedFS reachable with conditional writes behaving.
- **Harness:** `flame preflight --json`, one static binary for amd64 and arm64. It is the
  **same binary that runs on each Pi** when the cluster returns (section 9). Wraps and
  replaces today's `agent_work/scripts/kvm-smoke.sh`.
- **Built:** Go module, package layout from CODING-APPROACH.md, `compose.yaml`, `Makefile`,
  `agent_work/scripts/gate.sh` (the standard gate), the import-boundary check, CI that
  builds for linux/amd64 and linux/arm64.
- **Properties:** I9 for IDs and bucket keys (format/parse are inverse; no key is a prefix
  of another kind's key).
- **Decision recorded here:** SDK or launcher (6.1), with the probe output in
  `docs/knowledge/`.

### Slice 1 — One job, one microVM, one machine

- **Demonstrable:** `flame run-local --image <dir> --input data.bin -- sh -c '…'` boots a
  microVM, runs the command, prints the exit code and log, and leaves the output files in a
  directory. No control plane, no bucket.
- **Harness:** `make demo-s1`: a success, a non-zero exit, a timeout, an output that is too
  large, each with its expected classification and a verdict. `make demo-s1-arm64`: boots
  the arm64 kernel, rootfs and `flame-init` under QEMU full-system emulation on vm-1 (slow,
  no KVM needed) to prove the ARM image before any Pi exists. Needs `qemu-system-arm`
  installed (section 11).
- **Built:** `flame-init`; `internal/guestio` (tar on block device); `vmm.Runner` with the
  Firecracker and process implementations; the image recipe in `images/` producing a
  supported kernel (6.1) and an Alpine rootfs for **both** architectures from one script.
- **Properties:** I9 for tar streams (any generated file tree within limits survives the
  trip; truncated or random device contents give an error, never a panic or an over-read).
  Classification is total: every combination of exit record, VM exit and deadline maps to
  exactly one attempt state. Runner contract suite on both runners (the Firecracker one
  with a small case count, since each case boots a VM).

### Slice 2 — The bucket as the record

- **Demonstrable:** `flame image push`, `flame job submit --standalone`, then a standalone
  agent runs the job and `flame job result <id>` and `flame job logs <id>` read everything
  back from the bucket. Postgres is not running.
- **Harness:** `make demo-s2`: pushes the image, submits five jobs, runs them, lists the
  bucket tree, and a second step races eight committers on one job's `result.json` and
  shows one winner.
- **Built:** `internal/objstore` (interface, S3 adapter, in-memory fake, fault-injecting
  wrapper), blob store and node cache, key layout, spec/outcome/result documents.
- **Properties:** I4 under generated interleavings of N committers with dropped responses
  and retries. Object-store contract suite against the fake and SeaweedFS (create-if-absent
  and compare-and-swap give exactly one winner; read-after-write; list order for our keys).
  Blob store: a blob read back hashes to its key; a corrupted download is rejected and not
  cached; the cache never exceeds its cap.

### Slice 3 — Control plane and queue, one node

- **Demonstrable:** `flamed` and one agent as separate processes. `flame job submit`
  returns an id at once; `flame job ls` and `flame job get` show jobs moving through
  states; `flame job history` shows the transitions.
- **Harness:** `make demo-s3`: Compose up, 20 jobs including failures and a timeout, a
  `flamed` restart in the middle, then the verdict from the bucket and the database.
- **Built:** `internal/control` (submit, claim, heartbeat, complete, reaper), `pgstore`
  with migrations and sqlc queries, `internal/httpapi`, the typed client, the agent's claim
  loop.
- **Properties:** the stateful model test on real Postgres over {submit, claim, heartbeat,
  complete, fail, advance clock, restart control plane}: I1, I2, I3, I4, I8, and I5 at
  quiescence.

### Slice 4 — Nodes join and leave

- **Demonstrable:** agents started and stopped while work runs. `flame node ls` shows
  states and incarnations. A drained node hands work back; a killed node's work is rerun
  elsewhere; a node that returns is fenced and rejoins.
- **Harness:** `make demo-s4` (the "churn" demo): three agents on vm-1, 30 jobs, then kill
  one agent with SIGKILL by its recorded PID, start a fourth, drain another, freeze one with
  SIGSTOP past the TTL and resume it. Prints a timeline from `job_events` and the verdict:
  every job terminal, one result each, no attempt on a non-`ACTIVE` node.
- **Built:** register, incarnations, drain, release, deregister, node reaper, self-fencing,
  leftover-VM cleanup on agent start, join token.
- **Properties:** the model test extended with {join, vanish, return with stale
  incarnation, drain, release, late complete}: I1–I8, with emphasis on I6 and I7.

### Slice 5 — Mixed architectures and the Pi cluster

- **Demonstrable:** an x86 node and ARM nodes in one cluster; a job with `arch: any` runs
  on either, pinned jobs only on a matching node.
- **Harness:** `make demo-s5` with vm-1 plus the Pis over Tailscale, following the runbook
  in section 9. Until the Pis are back, the slice's arm64 leg is the QEMU check from slice
  1 and the scheduling logic is proven by properties; the slice is marked "landed, Pi leg
  pending" and later slices do not wait for it.
- **Built:** per-arch manifests end to end, arch-aware claim, agent packaging for the Pi
  (systemd unit, config file), per-arch boot arguments.
- **Properties:** I6 for architecture under generated mixed clusters; a manifest missing an
  architecture makes a pinned job `FAILED` with a clear reason, never stuck.

### Slice 6 — Seeing it run

- **Demonstrable:** `flame job logs -f` follows a running job; `flame top` shows nodes,
  queue depth, queue age and running attempts; metrics are exported.
- **Harness:** `make demo-s6`: a job that prints for a minute, followed live from another
  terminal, with the delay between the guest printing a line and the CLI showing it.
- **Built:** live log segments, state snapshots and the telemetry adapter
  (CODING-APPROACH.md), bounded `job_events` retention.
- **Properties:** log segments are numbered without gaps and their concatenation equals
  the captured console bytes, for any chunking and any point at which the VM is killed.

### Slice 7 — Rebuild and garbage collection

- **Demonstrable:** `flamed rebuild` recreates Postgres from the bucket. `flame gc` removes
  the outputs of losing attempts, old logs past retention and blobs nothing refers to.
- **Harness:** `make demo-s7`: run a workload, snapshot the tables, drop the database,
  rebuild, diff. Then run GC and show bytes reclaimed and every finished job still readable.
- **Built:** the reconciler, rebuild, mark-and-sweep GC with a grace period (a blob
  uploaded for a job that is not yet submitted must survive), `node_blobs` and cache-aware
  claim.
- **Properties:** I10 from any state the model test can reach. GC safety: after any
  interleaving of submits and GC runs, every blob referenced by an accepted job exists.

### Slice 8 — Hardening

- **Demonstrable:** Firecracker under the jailer with cgroup limits; overload on the API
  answered with 429 rather than slowness; agents without full bucket credentials.
- **Harness:** `make demo-s8`: a job that tries to exhaust memory and a fork bomb, both
  contained; a submit flood answered with fast rejections while running work is unaffected.
- **Built:** jailer integration, admission control and rate limits, scoped or presigned
  bucket access, the fault harness for the HTTP boundary (slow, hung, reset connections).
- **Properties:** admission never accepts past the configured bound; a rejected submit
  leaves no trace in the bucket or the database.

Slices 5 and 6 are independent of each other and of 7, so they can be built in parallel
once 4 lands. Slice 8 moves earlier if Nick wants other people's code on the cluster.

## 9. The Pi cluster: approach, front-loaded

The Pis are ARM. What that changes, and what is done before they return.

**What differs from x86**

| Area | x86_64 (vm-1) | aarch64 (Pi) |
|---|---|---|
| Firecracker binary | release tarball, x86_64 | release tarball, aarch64, same version |
| Guest kernel format | uncompressed ELF `vmlinux` | uncompressed `Image` (PE). Different file, different build. |
| Guest rootfs | amd64 userland | arm64 userland. Nothing is shared but the recipe. |
| Boot arguments | `console=ttyS0 reboot=k panic=1 pci=off` | `keep_bootcon console=ttyS0 reboot=k panic=1` per the Firecracker getting-started guide; **confirm on the device**. |
| Power-off | `reboot=k` triggers a keyboard-controller reset that Firecracker treats as exit | PSCI. `flame-init` calls the same `reboot(2)`; that Firecracker exits cleanly is **confirmed on the device**. |
| Interrupt controller | emulated APIC | the host's GIC. Firecracker's CI runs on server ARM chips; whether the Pi's GIC version is accepted by v1.17 is **the first thing the preflight answers**. |
| Host page size | 4K | Firecracker validates 4K hosts only. Some Pi kernels default to 16K pages. If `getconf PAGESIZE` is not 4096, the Pi must boot a 4K kernel (a boot-config change, Nick's call). |
| CPU features | CPUID templates | none needed; nodes report arch and the plan never migrates a VM. |
| Resources | 7 GiB, SSD | likely less RAM, SD-card I/O. Small blob-cache cap, fewer slots per node. |
| Snapshots | not used | not used. They are not portable across architectures anyway. |

**Design choices already made so the Pis are an addition, not a port**

- Image manifests carry per-architecture digests from the first version (section 3.1).
- Jobs default to `arch: any`; nodes report their architecture at registration.
- Host-side data transfer is pure Go with no `mkfs` or mounts (section 4).
- Every binary builds with `CGO_ENABLED=0` for linux/arm64 in the gate from slice 0.
- The agent only dials out, so Tailscale needs no changes.
- One image script builds both architectures on vm-1: it unpacks a tarball and
  cross-compiles `flame-init`, and never executes ARM code.

**Before the Pis return (on vm-1)**

1. Slice 0: `flame preflight` cross-compiled for arm64.
2. Slice 1: arm64 kernel and rootfs built; booted under QEMU emulation to prove the image
   and `flame-init`. This does not test Firecracker or KVM on ARM, and says so.
3. Slices 3–4: the control plane proven with several agents on vm-1.

**When the Pis return (runbook, becomes `docs/pi-cluster.md` in slice 0)**

1. Per Pi, record: model, RAM, OS and kernel version, `getconf PAGESIZE`, `uname -m`,
   whether `/dev/kvm` exists, free disk, storage type. Save to `docs/knowledge/`.
2. Copy `flame preflight` and the aarch64 Firecracker release to one Pi. Run it. It
   reports each of the "confirm on the device" items above as pass or fail with the error
   text.
3. If the SDK fails there and the launcher works, switch to the launcher (6.1).
4. Start one agent on that Pi against `flamed` on vm-1 and run `demo-s5` with one ARM node.
5. Roll out to the other three; run `demo-s4`'s churn against the mixed cluster, including
   pulling the power on a Pi.
6. Record timings (boot, blob fetch, job overhead) next to vm-1's.

If the preflight shows Firecracker cannot run on these Pis at all (no KVM in the kernel, an
unsupported interrupt controller with no workaround), the Pis can still join as nodes using
the process runner, clearly labelled, and Nick decides whether that is worth having.

## 10. Decided by this plan

| # | Decision | Reason in one line |
|---|---|---|
| D1 | Work is a batch job: one command, one fresh microVM, files in, files out. | The smallest model that exercises everything Nick listed. |
| D2 | At-least-once execution, one committed result enforced by create-if-absent on `result.json`. | The store checks the token; no clock or lease has to be trusted. |
| D3 | Bucket first, Postgres second; Postgres is rebuildable. | Makes "lean on object storage" testable (I10) instead of a slogan. |
| D4 | Membership, leases and the queue live in Postgres, not the bucket. | Heartbeat-rate data exceeds what conditional writes on one object sustain. |
| D5 | Agents pull; nothing dials a node. | Dynamic membership and NAT'd Pis work with no network setup. |
| D6 | HTTP/JSON on the standard library, not gRPC. | Harnesses and Nick can drive it with curl; no code-generation toolchain. |
| D7 | Guests have no network; data moves as tar streams on block devices. | Removes TAP, NAT and IP allocation from v1; identical on both architectures. |
| D8 | The Go SDK is used only if it passes the slice 0 probe; otherwise the config-file launcher. | The SDK's last release is from 2022; the launcher is already proven by hand. |
| D9 | A process runner exists beside the Firecracker runner. | Fast control-plane tests, and the fallback when KVM is missing. |
| D10 | A lost attempt counts against `max_attempts`; an abandoned one does not. | Bounds jobs that kill nodes without punishing drains. |
| D11 | A late success from a lost attempt is accepted; a late failure is ignored. | Never throw away finished work; never double-count a failure. |
| D12 | One `flamed` in v1, written so that more could run later. | It is stateless and restart-safe; high availability is not yet needed. |
| D13 | Postgres 17 and SeaweedFS 4.48 under Compose for development. | Already on vm-1 with known behaviour. |
| D14 | Property tests use an injected clock and real Postgres; no simulator. | Nick's testing direction for this project. |
| D15 | Read-only shared rootfs; scratch space is a tmpfs in guest memory. | No per-VM copy of the image; no state survives an attempt. |
| D16 | No jailer until slice 8. | Only Nick's own work runs until then. |

## 11. Nick's call

1. **Is batch the right meaning of "work"?** If the real target is long-running services or
   interactive agent sandboxes, D1 and D7 change and so does half the plan.
2. **Will jobs need network access** (package installs, API calls)? D7 says no for now.
3. **Which document is "the object-storage-as-infrastructure book"?** This plan used the
   2026-11-15 research in agentic-platforms-ideas (section 0). Point to the right one if
   that is wrong.
4. **The Pis:** models, RAM and OS; who brings them back; whether agents may install
   Firecracker on them and, if they run 16K pages, switch them to a 4K kernel.
5. **May `qemu-system-arm` be installed on vm-1** for the pre-Pi ARM check? Disk is at 84%.
6. **Will anyone else's code run on this cluster?** If yes, slice 8 moves ahead of 5.
7. **Where does it run for real** after the lab: stay on SeaweedFS and Compose on vm-1, or
   move to S3 or R2 and a hosted Postgres? Nothing in v1 depends on the answer.
8. **If the SDK fails the probe**, the plan drops it for the launcher (D8). Nick named the
   SDK, so this is his to veto.
9. **Build seats.** The plan assumes Opus builds and Fable reviews, per the machine
   protocol, one fresh agent per slice.
