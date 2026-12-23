# Flamethrower

A control plane that sends work to a cluster of Firecracker microVMs. Nodes join and leave
while work runs. Object storage is the durable record; Postgres holds the live and cached
data.

**Status: slices 0 and 1 built on branch `opus/build`** (awaiting review). Read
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
| Slice 1, emulated ARM | Reports `PENDING` until qemu-system-aarch64 is installed (PLAN.md 11 q5) | `make demo-s1-arm64` |

Run a command in a microVM yourself (as root, after `make build images`):

```sh
bin/flame run-local --input data.bin=./data.bin --out /tmp/out -- sh -c 'sha256sum in/data.bin > out/sum.txt'
```

Flags: `--launcher sdk|config-file`, `--timeout`, `--vcpus`, `--mem-mib`, `--scratch-mib`, `--output-mib`, `--log-mib`,
`--json`. Tests: `make test` (offline), `make test-prop`, `make test-int` (needs
`make deps-up`), `make test-vm` (boots VMs). Gate: `agent_work/scripts/gate.sh <base>`.

Each slice in the plan adds a row here.

## Watching a cluster

`bin/flame top` (with `FLAME_URL` and `FLAME_API_TOKEN`) shows nodes, queue depth, queue age and running attempts,
refreshing every 2 s; `--once` prints one frame and `--json` the status (`GET /v1/status`) once. `flamed` serves
Prometheus metrics at `http://127.0.0.1:27790/metrics` (`--metrics-listen`, env `FLAME_METRICS_LISTEN`; empty
disables). The endpoint has no token, so keep it on a private address. `job_events` are kept for 7 days after a
job ends (env `FLAME_EVENTS_RETENTION`).
