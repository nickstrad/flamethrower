# Flamethrower

A control plane that sends work to a cluster of Firecracker microVMs. Nodes join and leave
while work runs. Object storage is the durable record; Postgres holds the live and cached
data.

**Status: planning.** There is no product code yet. Read [PLAN.md](PLAN.md) for the design
and the order it will be built in, and [STATE.md](STATE.md) for where things stand.

| Document | What it is |
|---|---|
| [PLAN.md](PLAN.md) | Architecture, storage split, VM lifecycle, slices, risks, open questions |
| [CODING-APPROACH.md](CODING-APPROACH.md) | How Go code is written and tested here |
| [AGENTS.md](AGENTS.md) | Rules for agents working in this repository |
| [agent_work/](agent_work/README.md) | The agents' workbench: work logs, pain points, scripts, notes |

## What works today

| Demo | Shows | Run |
|---|---|---|
| KVM smoke | This host can boot a Firecracker microVM | `agent_work/scripts/kvm-smoke.sh` |

Each slice in the plan adds a row here.
