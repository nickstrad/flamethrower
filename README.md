# Flamethrower

[![gate](https://github.com/nickstrad/flamethrower/actions/workflows/gate.yml/badge.svg?branch=main)](https://github.com/nickstrad/flamethrower/actions/workflows/gate.yml)

A control plane that sends work to a cluster of Firecracker microVMs. Nodes join and leave
while work runs. Object storage is the durable record; Postgres holds the live and cached
data.

**Status: slices 0–8 are on `main`**, reviewed and passing; slice 9 is planned. The
platform runs on x86_64 hosts with KVM only (PLAN.md D26). Read
[PLAN.md](PLAN.md) for the design and the order it is built in, and [STATE.md](STATE.md) for
where things stand.

| Document | What it is |
|---|---|
| [docs/ux-work-guide.md](docs/ux-work-guide.md) | For people submitting work: preparing, submitting, watching and collecting jobs, cancelling, and the current rough edges |
| [docs/diagram/](docs/diagram/README.md) | C4 diagrams drawn from the code: system context, containers (every process, store and connection, who dials whom), the components of `flamed` and `flame-agent`, and the commit rule step by step |
| [PLAN.md](PLAN.md) | Guarantee, architecture, commit rule, storage split, VM lifecycle, invariants, slices, risks, open questions |
| [CODING-APPROACH.md](CODING-APPROACH.md) | How Go code is written and tested here |
| [AGENTS.md](AGENTS.md) | Rules for agents working in this repository |
| [agent_work/](agent_work/README.md) | The agents' workbench: work logs, pain points, scripts, notes |

## What works today

| Demo | Shows | Run |
|---|---|---|
| Slice 0: preflight | Static linux/amd64 artifacts; KVM, pinned Firecracker/kernel/rootfs digests, cgroup v2, slot locks, the launcher qualification table, Postgres, object-store conditional writes; `preflight --remote` against this run's flamed; wrong digests must FAIL | `make deps-up images && make demo-s0` (or `bin/flame preflight [--json]`) |
| Slice 1: one job, one microVM | `flame run-local` classification cases (a link in `/work/out` is `output_invalid`, PLAN.md D32), children left running, launcher killed mid-run leaves no VMM | `make demo-s1` |
| Slice 2: the first distributed job | `flamed` + one agent: image push, five jobs (one failing), bucket tree, rows, the audit oracle; the object-store contract table on SeaweedFS | `make demo-s2` |
| Slice 3: the failure contract | Every flamed and agent crash point, an agent SIGKILLed mid-run, a 10 s object-store outage; every job converges with no new request | `make demo-s3` |
| Slice 4: churn | Three agents, 30 jobs: kill during launch (left down), crash mid-upload, join, drain, freeze past the TTL, stale identity copy refused, three cancels, a no-VM node; then a drain that hands a running job back | `make demo-s4` |
| Slice 5: placement and packaging | The agent as a `Delegate=yes` systemd unit; jobs run only on a node whose arch is in their set; a job too large for the node waits with `no_eligible_node` and is never dispatched; a pin to an unsupported arch is refused at submit and writes nothing; stopping the unit drains and deregisters the node | `make demo-s5` |
| Slice 6: seeing it run | `flame job logs -f` follows a 60-line job live (median delay ~1.5 s), byte for byte equal to the segments the harness concatenates itself; `flame top`; `/metrics` | `make demo-s6` |
| Slice 8 (part): the jailer | Opt-in `--jailer` / `FLAME_JAILER`: both launchers pass the runner contract jailed; a SIGKILLed launcher leaves no jailed VMM; `flame preflight --jailed` | `FLAME_TEST_KVM=1 go test -p 1 ./internal/vmm/...`, `FLAME_JAILER=/opt/lab-firecracker/bin/jailer scripts/demo-s1.sh` |
| Slice 7: rebuild and offline GC | Drop Postgres mid-workload, `flamed rebuild` twice, old agents fenced, work reruns; `flamed gc --delete` offline under the maintenance lock; blob-by-blob verification | `make demo-s7` |
| Slice 8: hardening | Every agent jailed (VMM checked: uid 64000, no capabilities, NoNewPrivs, seccomp 2, own mount namespace); disk filled to the reserve gets no work; memory bomb and fork bomb contained in their VMs; a 400-submit flood answered with fast 429s (admission bounds, `FLAME_MAX_SUBMITS` and friends) while long jobs finish; refused submits leave no row and no spec | `make demo-s8` (root: mounts a tmpfs; `DEMO_JAILER=` runs unjailed and ends `PENDING (jailer)`) |
| Images a user can make (N4) | `flame image build` from a directory (the Alpine minirootfs), a `docker export` tar and a `docker save` archive (curlimages/curl, already on the host: nothing is pulled), each pushed; one job per image on a real VM using the image's own tool, output digests equal to the fixtures; `flame image ls` shows the three tags once each with the digests `image get` returns, paged one at a time and filtered by name; `--verify` boots one; three hostile archives (a path out of the root, a device node, a link out of the tree) refused with no output, no tag and nothing in the scratch directory | `make demo-image` (`PENDING (docker legs)` when `curlimages/curl:latest` is not on the host; `DEMO_IMAGE_DOCKER=` names another) |
| Slice 8 probe: exact boundaries | x86_64, unjailed, one agent. Admission with burst 2 and a token every 2 s: of three simultaneous submits two are admitted; three sent 0.2 s before the refill are all refused, three sent 0.2 s after it admit exactly one, a refused ID resent later is admitted, and admissions never pass 2 + 0.5 per second; refused IDs leave no row and no spec; a long job runs through it on one attempt. Disk reserve to the 4 KiB block on a private tmpfs: one block under the reserve the node sends no claim at all; one block under reserve + the job's disk it keeps claiming and is granted nothing; one block over it is granted, with the right output | `make probe-s8` (root: mounts a tmpfs; boots VMs, not part of the gate; about 1.5 minutes; on a non-x86_64 host it fails at once) |

What each demo checks, against the plan's own sentences, and where a check is weaker than
the plan (slice 4's upload kill): [docs/knowledge/demo-oracles.md](docs/knowledge/demo-oracles.md).
Output lines marked `negative leg` are cases that must fail, run to show the check can.

Every demo prints its steps and ends in `VERDICT: PASS`, `FAIL` or `PENDING (<leg>)`. They
need `make deps-up images build` first and run as root (KVM, cgroups). Each run uses its
own Postgres schema and prefix of the `flamethrower-demo` bucket and deletes both when it
exits (`DEMO_KEEP=1` keeps them, with the run directory, for debugging). The development
SeaweedFS holds 100 volumes of 64 MB and every run pushes the ~110 MB image, so kept runs
fill it: `scripts/clean-demo-store.sh` empties the demo bucket and frees its volumes
(`--status` shows use; `--prefix RUNID` deletes one run). A bucket demo failing with
HTTP 500 "no writable volumes" means the store is full. A cluster by hand:

```sh
export FLAME_PG_URL='postgres://flame:flame-dev@127.0.0.1:25432/flame?sslmode=disable' \
  FLAME_S3_ENDPOINT=http://127.0.0.1:28333 FLAME_S3_ACCESS_KEY=flamed FLAME_S3_SECRET_KEY=flamed-dev-secret
bin/flamed migrate && bin/flamed serve &                      # API on 127.0.0.1:7700
bin/flame-agent --state-dir /tmp/agent1 --vcpus 2 --mem-mib 1024 &
bin/flame image push demo:v1 images/out/x86_64
bin/flame job submit --wait --image demo:v1 -- sh -c 'uname -a > out/u.txt'
bin/flame job logs -f <job_id>; bin/flame job result <job_id> --extract /tmp/out
bin/flame node ls; bin/flame node drain --wait <name|id-prefix>; bin/flame job cancel <job_id>; bin/flame gc
```

Scripting the CLI (N6): `job wait [--timeout D]`, `job result` and `job submit --wait
[--wait-timeout D]` exit 0 only for `SUCCEEDED`, 5 for `FAILED`, 3 for `CANCELLED` and 4
when the job is not terminal yet (a timeout, or `result`/`logs` of a running job); 1 is
any other error and 2 a usage error (`flame --help` prints the table). A failed job's
result names its final attempt with that attempt's reason and exit code (PLAN.md D41).
`job logs --attempt N|ID` and `job result --attempt N|ID [--extract DIR]` read any
attempt whose files are stored; `job ls --state STATE` filters; node commands take a
name or a unique ID prefix; `job cancel` resends on an infrastructure error. The full
walk-through: [docs/ux-work-guide.md](docs/ux-work-guide.md).

Operating details (every variable, crash point and route): [docs/knowledge/operating-flamethrower.md](docs/knowledge/operating-flamethrower.md).
Systemd packaging for nodes: `deploy/systemd/`.

Build your own image from a root filesystem (no root needed, nothing from it is run;
`docs/knowledge/guest-contract.md` says what the build adds and checks):

```sh
docker save python:3.12-alpine -o py.tar         # or: docker create … && docker export …, or a directory
bin/flame image build py.tar --out /tmp/py-img --verify   # image.json, vmlinux, rootfs.ext4
bin/flame image build py.tar --push py:3.12               # build and push in one step
bin/flame image ls [NAME]                                 # tags, manifest digests, archs, when written
```

Flags: `--format auto|dir|tar|docker-save|oci`, `--size`, `--headroom`, `--kernel` (default:
the pinned kernel from `--pins`), `--init` (default: `flame-init` beside `flame`),
`--drop-special`, `--verify [--verify-cmd ARG]...`, `--expect`, `--scratch`, `--json`.

Run a command in a microVM yourself (as root, after `make build images`):

```sh
bin/flame run-local --input data.bin=./data.bin --out /tmp/out -- sh -c 'sha256sum in/data.bin > out/sum.txt'
```

Flags: `--launcher sdk|config-file`, `--jailer PATH` (run Firecracker under the jailer:
chroot, uid `--jail-uid`/`--jail-gid`, default 64000, Firecracker's seccomp filter; also
`FLAME_JAILER`; empty = off; see [docs/knowledge/jailer.md](docs/knowledge/jailer.md)), `--timeout`, `--vcpus`, `--mem-mib`, `--scratch-mib`, `--output-mib`, `--log-mib`,
`--json`. Tests: `make test` (offline), `make test-prop`, `make test-int` (needs
`make deps-up`; includes the agent's stateful property against the real control plane,
`internal/agentprop`), `make test-seeds` (seeds that once failed), `make test-s3-restart`
(restarts the shared SeaweedFS: an acknowledged write survives it), `make test-vm` (boots
VMs). Gate: `agent_work/scripts/gate.sh <base>`; it runs test-int, test-seeds and
test-s3-restart and fails when an integration test skips outside
`agent_work/scripts/gate-skip-allowlist.txt`. When a test fails the gate prints that
test's output, and a gate that failed keeps its full logs under
`/tmp/flamethrower-gate-failed/` (in `GATE_LOG_DIR` when that is set, as CI sets it). `agent_work/scripts/gate-selftest.sh` shows,
in about a second, that the gate's log checks and `check-agent-work.sh` reject bad input.


## CI

One GitHub Actions workflow, [`.github/workflows/gate.yml`](.github/workflows/gate.yml),
runs the gate (`agent_work/scripts/gate.sh`, CODING-APPROACH.md section 9) on every push
to `main` and every pull request, on a hosted x86_64 Ubuntu runner, as root as on vm-1.
The base is the pull request's base, or for a push the commit before it, so
`check-agent-work.sh` judges what the push added: every push to `main` needs a new work
log. The gate's logs are kept as the run's `gate-logs` artifact. The run does exactly the
gate; like the gate on vm-1 it boots no microVM (`make test-vm`, the demos and
`make test-prop` stay manual). What differs from vm-1:
[agent_work/kb/ci-runner-vs-vm1.md](agent_work/kb/ci-runner-vs-vm1.md).

## Watching a cluster

`bin/flame top` (with `FLAME_URL` and `FLAME_API_TOKEN`) shows nodes, queue depth, queue age and running attempts,
refreshing every 2 s; `--once` prints one frame and `--json` the status (`GET /v1/status`) once. `flamed` serves
Prometheus metrics at `http://127.0.0.1:27790/metrics` (`--metrics-listen`, env `FLAME_METRICS_LISTEN`; empty
disables). The endpoint has no token, so keep it on a private address. `job_events` are kept for 7 days after a
job ends (env `FLAME_EVENTS_RETENTION`).
