# Flamethrower

A control plane that sends work to a cluster of Firecracker microVMs. Nodes join and leave
while work runs. Object storage is the durable record; Postgres holds the live and cached
data.

**Status: slices 0–8 built on branch `opus/build`** (awaiting review; slice 5's ARM legs
are `PENDING`: the emulated leg needs its driver, and the Pis cannot run Firecracker). Read
[PLAN.md](PLAN.md) for the design and the order it is built in, and [STATE.md](STATE.md) for
where things stand.

| Document | What it is |
|---|---|
| [PLAN.md](PLAN.md) | Guarantee, architecture, commit rule, storage split, VM lifecycle, invariants, slices, risks, open questions |
| [CODING-APPROACH.md](CODING-APPROACH.md) | How Go code is written and tested here |
| [AGENTS.md](AGENTS.md) | Rules for agents working in this repository |
| [agent_work/](agent_work/README.md) | The agents' workbench: work logs, pain points, scripts, notes |

## What works today

| Demo | Shows | Run |
|---|---|---|
| Slice 0: preflight | Static per-arch artifacts; KVM, pinned Firecracker/kernel/rootfs digests, cgroup v2, slot locks, the launcher qualification table, Postgres, object-store conditional writes | `make deps-up images && make demo-s0` (or `bin/flame preflight [--json]`) |
| Slice 1: one job, one microVM | `flame run-local` classification cases, children left running, launcher killed mid-run leaves no VMM | `make demo-s1` |
| Slice 1, emulated ARM | Reports `PENDING`: qemu-system-aarch64 is installed and the arm64 guest boots under it (`agent_work/scripts/qemu-arm64-probe.sh`), but the driver that runs a job is not written (PLAN.md section 9) | `make demo-s1-arm64` |
| Slice 2: the first distributed job | `flamed` + one agent: image push, five jobs (one failing), bucket tree, rows, the audit oracle; the object-store contract table on SeaweedFS | `make demo-s2` |
| Slice 3: the failure contract | Every flamed and agent crash point, an agent SIGKILLed mid-run, a 10 s object-store outage; every job converges with no new request | `make demo-s3` |
| Slice 4: churn | Three agents, 30 jobs: kill during launch (left down), crash mid-upload, join, drain, freeze past the TTL, stale identity copy refused, three cancels, a no-VM node | `make demo-s4` |
| Slice 5: mixed architectures | Cross-build and aarch64 image (PASS), emulated and native ARM legs `PENDING`; arch-aware placement and refusal on vm-1; the agent as a `Delegate=yes` systemd unit | `make demo-s5` |
| Slice 6: seeing it run | `flame job logs -f` follows a 60-line job live (median delay ~1.5 s); `flame top`; `/metrics` | `make demo-s6` |
| Slice 8 (part): the jailer | Opt-in `--jailer` / `FLAME_JAILER`: both launchers pass the runner contract jailed; a SIGKILLed launcher leaves no jailed VMM; `flame preflight --jailed` | `FLAME_TEST_KVM=1 go test -p 1 ./internal/vmm/...`, `FLAME_JAILER=/opt/lab-firecracker/bin/jailer scripts/demo-s1.sh` |
| Slice 7: rebuild and offline GC | Drop Postgres mid-workload, `flamed rebuild` twice, old agents fenced, work reruns; `flamed gc --delete` offline under the maintenance lock; blob-by-blob verification | `make demo-s7` |
| Slice 8: hardening | Every agent jailed (VMM checked: uid 64000, no capabilities, NoNewPrivs, seccomp 2, own mount namespace); disk filled to the reserve gets no work; memory bomb and fork bomb contained in their VMs; a 400-submit flood answered with fast 429s (admission bounds, `FLAME_MAX_SUBMITS` and friends) while long jobs finish; refused submits leave no row and no spec | `make demo-s8` (root: mounts a tmpfs; `DEMO_JAILER=` runs unjailed) |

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
bin/flame node ls; bin/flame node drain <node_id>; bin/flame job cancel <job_id>; bin/flame gc
```

Operating details (every variable, crash point and route): [docs/knowledge/operating-flamethrower.md](docs/knowledge/operating-flamethrower.md).
Systemd packaging for nodes: `deploy/systemd/`.

Run a command in a microVM yourself (as root, after `make build images`):

```sh
bin/flame run-local --input data.bin=./data.bin --out /tmp/out -- sh -c 'sha256sum in/data.bin > out/sum.txt'
```

Flags: `--launcher sdk|config-file`, `--jailer PATH` (run Firecracker under the jailer:
chroot, uid `--jail-uid`/`--jail-gid`, default 64000, Firecracker's seccomp filter; also
`FLAME_JAILER`; empty = off; see [docs/knowledge/jailer.md](docs/knowledge/jailer.md)), `--timeout`, `--vcpus`, `--mem-mib`, `--scratch-mib`, `--output-mib`, `--log-mib`,
`--json`. Tests: `make test` (offline), `make test-prop`, `make test-int` (needs
`make deps-up`), `make test-seeds` (seeds that once failed), `make test-s3-restart`
(restarts the shared SeaweedFS: an acknowledged write survives it), `make test-vm` (boots
VMs). Gate: `agent_work/scripts/gate.sh <base>`; it runs test-int, test-seeds and
test-s3-restart and fails when an integration test skips outside
`agent_work/scripts/gate-skip-allowlist.txt`.


## Watching a cluster

`bin/flame top` (with `FLAME_URL` and `FLAME_API_TOKEN`) shows nodes, queue depth, queue age and running attempts,
refreshing every 2 s; `--once` prints one frame and `--json` the status (`GET /v1/status`) once. `flamed` serves
Prometheus metrics at `http://127.0.0.1:27790/metrics` (`--metrics-listen`, env `FLAME_METRICS_LISTEN`; empty
disables). The endpoint has no token, so keep it on a private address. `job_events` are kept for 7 days after a
job ends (env `FLAME_EVENTS_RETENTION`).

Sol's reassigned slice 2/3/7 resiliency cases live in
`agent_work/adversarial/sol/`. After starting the owned campaign Compose project
(`FLAME_PG_PORT=35432 FLAME_S3_PORT=38333 docker compose -p flamethrower-adv-sol up -d --wait`)
and building with `GOMAXPROCS=2 GOFLAGS=-p=2 make -s build images`, run
`SOL237_RACE=1 bash agent_work/adversarial/sol/run.sh <case-id> 731` or
`SOL237_RACE=1 bash agent_work/adversarial/sol/run237-all.sh 731`. The cases are `s3-repair`,
`s3-expiry`, `s7-gc`, `s7-pages`, `s2-decide`, `s2-store`, `s2-submit`,
`s3-backlog`, and `s7-damage`; storage restart touches only that owned Compose
project. Coverage and administrative recovery leads are in
[Sol's findings](agent_work/adversarial/FINDINGS-sol.md).

Supplemental integration against those owned services runs with
`bash agent_work/adversarial/sol/validate237.sh`. The standard gate's hardcoded shared
restart is deliberately excluded and reported pending. Scratch overlay mutation checks
are `bash agent_work/adversarial/sol/mutate237.sh pages`, `cache-pin`, or `cache-cap`;
case setup supplies the PG/S3 environment for the pages variant via run.sh.

After evidence is recorded, `python3 agent_work/adversarial/sol/cleanup237.py` removes
only the recorded quiescent fixtures and the private container IDs in versions.json.
Use the versions receipt from the matching owned run.
