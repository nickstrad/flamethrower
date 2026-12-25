# System context

Who uses Flamethrower and what it depends on outside itself. One box is the whole system;
[containers.md](containers.md) opens it. Notation and upkeep: [README.md](README.md).

Checked against the code at `14582dd` (2026-12-25).

## Diagram

```mermaid
flowchart TB
  submitter["<b>Submitter</b><br/>[Person]<br/>prepares and submits jobs,<br/>follows logs, reads results"]
  operator["<b>Operator</b><br/>[Person]<br/>runs flamed and the node agents,<br/>drains nodes, GC, rebuild, audit"]
  flamethrower["<b>Flamethrower</b><br/>[Software system]<br/>runs batch jobs in Firecracker microVMs<br/>on a cluster of nodes that join and leave;<br/>Postgres holds live data, an S3 object store the record"]
  firecracker["<b>Firecracker and jailer</b><br/>[External software, v1.19.0]<br/>/opt/lab-firecracker, installed by lab-tools;<br/>read-only here"]
  host["<b>Node Linux host</b><br/>[External system]<br/>KVM, cgroup v2, systemd; x86_64 only"]

  submitter -->|"(1) flame CLI"| flamethrower
  operator -->|"(2) flame, flamed"| flamethrower
  flamethrower -->|"(3) one VMM per attempt"| firecracker
  flamethrower -->|"(4) /dev/kvm, cgroups"| host
  host -->|"(5) systemd starts the agent"| flamethrower

  classDef person fill:#08427b,stroke:#052e56,color:#fff
  classDef system fill:#1168bd,stroke:#0b4884,color:#fff
  classDef external fill:#999999,stroke:#6b6b6b,color:#fff
  class submitter,operator person
  class flamethrower system
  class firecracker,host external
```

<!-- c4-text: diagrams/context.py -->
```text
┌──────────────────────────────────┐          ┌──────────────────────────────────┐
│ Submitter                        │          │ Operator                         │
│ [Person]                         │          │ [Person]                         │
│ prepares and submits jobs,       │          │ runs flamed and the node agents, │
│ follows logs, reads results      │          │ drains nodes, GC, rebuild, audit │
└───────────────┬──────────────────┘          └─────────────┬────────────────────┘
                │                                           │
                │(1) flame CLI                              │(2) flame, flamed
                │                                           │
                ▼                                           ▼
              ┌──────────────────────────────────────────────────┐
              │ Flamethrower                                     │
              │ [Software system]                                │
              │ runs batch jobs in Firecracker microVMs on a     │
              │ cluster of nodes that join and leave; Postgres   │
              │ holds live data, an S3 object store the record   │
              └─────────┬───────────────────────┬────────────────┘
                        │                       │               ▲
                        │                       │               │
                        │(3) one VMM            │(4) /dev/kvm,  │ (5) systemd
                        │per attempt            │cgroups        │ starts the agent
                        │                       │               │
                        ▼                       ▼               │
┌──────────────────────────────────┐          ┌─────────────────┴────────────────┐
│ Firecracker and jailer           │          │ Node Linux host                  │
│ [External software, v1.19.0]     │          │ [External system]                │
│ /opt/lab-firecracker, installed  │          │ KVM, cgroup v2, systemd;         │
│ by lab-tools; read-only here     │          │ x86_64 only                      │
└──────────────────────────────────┘          └──────────────────────────────────┘
```

An arrow points from the side that acts: the caller, the process that starts the other, or
the side that opens the connection.

## Boxes

| Box | What it stands for | In the code |
|---|---|---|
| **Submitter** | Someone who runs work on the cluster: pushes images, submits jobs, follows logs, fetches results ([docs/ux-work-guide.md](../ux-work-guide.md)) | `internal/cli/jobs.go:jobCmd`, `internal/cli/image.go:imageCmd` |
| **Operator** | Someone who runs the services and the nodes: starts `flamed` and agents, drains and evicts nodes, runs GC, rebuild, preflight and the audit, watches `flame top` and `/metrics` ([docs/knowledge/operating-flamethrower.md](../knowledge/operating-flamethrower.md)) | `cmd/flamed/main.go:run`, `internal/cli/nodes.go:nodeCmd`, `internal/cli/top.go:topCmd`, `internal/cli/local_linux.go:preflightCmd`, `internal/cli/audit.go:auditCmd` |
| **Flamethrower** | The four binaries, Postgres and the object store ([containers.md](containers.md)) | `cmd/`, `internal/`, `compose.yaml` |
| **Firecracker and jailer** | The pinned Firecracker v1.19.0 and its jailer under `/opt/lab-firecracker`, owned by lab-tools and checked by digest (PLAN.md section 6.1) | `images/pins.env`, `internal/vmm/firecracker/config_linux.go:Config`, `cmd/flame-agent/main_linux.go:run` (`--firecracker`, `--jailer`) |
| **Node Linux host** | Each node's kernel and init: KVM, cgroup v2 with `cgroup.kill`, systemd for the agent unit; x86_64 only (PLAN.md D26) | `cmd/flame-agent/main_linux.go:checkVM`, `internal/vmm/cgroup/cgroup_linux.go:Open`, `deploy/systemd/flame-agent.service` |

## Arrows

| Arrow | From → to | Protocol, direction | Carried by |
|---|---|---|---|
| (1) | Submitter → Flamethrower | runs `flame job …` and `flame image push`; the CLI then talks HTTP/JSON to `flamed` and moves bytes through signed URLs ([containers.md](containers.md) arrows (1), (4), (5)) | `internal/cli/root.go:Main` |
| (2) | Operator → Flamethrower | runs `flamed serve`, `migrate`, `rebuild`, `gc`; `flame node`, `top`, `gc`, `preflight`, `debug audit`; reads `GET /metrics` | `cmd/flamed/main.go:run`, `cmd/flamed/metrics.go:startMetrics`, `internal/cli/root.go:Main` |
| (3) | Flamethrower → Firecracker and jailer | execs one VMM per attempt by explicit path, through the SDK launcher (API socket) or `--config-file`, optionally under the jailer | `internal/vmm/firecracker/sdk_linux.go:SDKRunner.Run`, `internal/vmm/firecracker/config_linux.go:Runner.Run`, `internal/vmm/firecracker/config_linux.go:setupJail` |
| (4) | Flamethrower → Node Linux host | opens `/dev/kvm` at agent start; creates one cgroup per attempt and kills through `cgroup.kill`; host-wide flocks | `cmd/flame-agent/main_linux.go:checkVM`, `internal/vmm/cgroup/cgroup_linux.go:Root.Create`, `internal/vmm/cgroup/cgroup_linux.go:Kill`, `internal/vmm/slots/slots_linux.go:Acquire` |
| (5) | Node Linux host → Flamethrower | systemd starts `flame-agent --cgroup-root self` with `Delegate=yes`, stops it with SIGTERM (drain) | `deploy/systemd/flame-agent.service`, `cmd/flame-agent/main_linux.go:ownCgroup` |

## Not drawn

- The tailnet between hosts (PLAN.md section 4.2): it gives reachability, not authority,
  and no code names it. The addresses involved are configuration (`FLAME_URL`,
  `FLAME_S3_ADVERTISED_ENDPOINT`).
- Building a guest image (`images/build-images.sh` for the base image, `flame image build`
  for a user's, N4): a build step on the builder's own disk, not a runtime dependency.
- Postgres and the object store sit inside the system box: they are Flamethrower's own
  stores, run from its `compose.yaml`, and only `flamed` holds their credentials.
