# Deployment

Where the containers of [containers.md](containers.md) run when Flamethrower is installed
on more than one host, and which connections cross the network between them. This is the
layout `make demo-cluster` (`scripts/demo-cluster.sh`) installs and checks: the control
plane on one host as an unprivileged user, agents on another as root (PLAN.md D39, D40,
section 4.2). The single-host development layout (`compose.yaml`, binaries run from a
checkout) is the same boxes on one kernel and is not drawn. Notation and upkeep:
[README.md](README.md).

Checked against the code at `5ca19af` plus chunk n1 (2026-12-25), and against a running
two-host cluster by `make demo-cluster`.

## Diagram

```mermaid
flowchart TB
  flame["<b>flame</b><br/>[CLI]<br/>on any host that reaches the two ports"]
  subgraph ctl["Control host: no root; systemd --user, Docker Compose"]
    flamed["<b>flamed</b><br/>[user unit flamed.service]<br/>listens on ADDR:7700, metrics on loopback"]
    pg[("<b>Postgres</b><br/>[Compose service]<br/>127.0.0.1:35432, loopback only")]
    s3[("<b>Object store</b><br/>[Compose service]<br/>S3 on ADDR:38333")]
  end
  subgraph node["Node host: root, system unit; nothing dials this host"]
    agent["<b>flame-agent</b><br/>[system unit, root]<br/>no listening socket"]
    vm["<b>microVM</b><br/>[jailed Firecracker]<br/>uid 64000, no network"]
  end

  flame -->|"(1) HTTP/JSON, API token"| flamed
  flame -->|"(2) signed URLs"| s3
  agent -->|"(3) HTTP/JSON, join token"| flamed
  agent -->|"(4) signed URLs"| s3
  flamed -->|"(5) SQL"| pg
  flamed -->|"(6) S3 API, keys"| s3
  agent -->|"(7) exec under the jailer"| vm

  classDef container fill:#1168bd,stroke:#0b4884,color:#fff
  classDef store fill:#438dd5,stroke:#2e6295,color:#fff
  class flame,flamed,agent,vm container
  class pg,s3 store
```

<!-- c4-text: diagrams/deployment.py -->
```text
╔══ Control host: no root; systemd --user, Docker Compose ═════════╗
║                                                                  ║
║  ┌────────────────────┐        ┌──────────────────────────────┐  ║      ┌──────────────────────┐
║  │ Postgres           │ (5) SQL│ flamed                       │  ║ (1)  │ flame                │
║  │ [Compose service]  │◀───────┤ [user unit flamed.service]   │◀─╪──────┤ [CLI]                │
║  │ 127.0.0.1:35432    │        │ listens on ADDR:7700,        │  ║      │ on any host that     │
║  │ loopback only      │        │ metrics on loopback          │  ║      │ reaches the two      │
║  └────────────────────┘        └────────────────────┬─────────┘  ║      │ ports: a node, the   │
║                                   ▲                 ▼ (6) keys   ║      │ control host,        │
║                                   │      ┌────────────────────┐  ║      │ another machine      │
║                                   │      │ Object store       │  ║ (2)  │ on the tailnet       │
║                                   │      │ [Compose service]  │◀─╪──────┤                      │
║                                   │      │ S3 on ADDR:38333   │  ║      │                      │
║                                   │      └────────────────────┘  ║      └──────────────────────┘
║                                   │                     ▲        ║
║                                   │                     │        ║
╚═══════════════════════════════════╪═════════════════════╪════════╝
                                    │                     │
          (3) HTTP/JSON, join token │                     │ (4) signed URLs
                                    │                     │
╔══ Node host: root, system unit ═══╪═════════════════════╪════════╗
║                                   │                     │        ║
║  ┌───────────────────────┐     ┌──┴─────────────────────┴─────┐  ║
║  │ microVM               │ (7) │ flame-agent                  │  ║
║  │ [jailed Firecracker]  │◀────┤ [system unit, root]          │  ║
║  │ uid 64000, no network │     │ no listening socket          │  ║
║  └───────────────────────┘     └──────────────────────────────┘  ║
║  nothing dials this host                                         ║
╚══════════════════════════════════════════════════════════════════╝
```

`ADDR` is the control host's address on the network the hosts share: a tailnet address
in PLAN.md's design. `flamed` and the S3 endpoint bind that address and no other, and the
same address is what they advertise: `FLAME_ADVERTISED_URL` is what agents and the CLI are
given as `FLAME_URL`, and `FLAME_S3_ADVERTISED_ENDPOINT` is the host every signed URL
names. Two ports on one address are the whole surface between hosts. The ports drawn are
the installer's defaults; `make demo-cluster` uses 37700, 37333, 37432 and 37791 so that it
can run beside an installed control plane.

Arrows (1) to (4) cross the network; (5), (6) and (7) stay on one host. There is no arrow
into the node host: an agent opens every connection it has, holds no listening socket, and
the control host never dials it. There is no TLS on (1) to (4) in v1; the tailnet
(WireGuard) encrypts them (PLAN.md section 4.2, item 6).

## Boxes

| Box | What it stands for | In the code |
|---|---|---|
| **flame** | The CLI, wherever it is run: on a node (the installer puts it in `/opt/flamethrower/bin`), on the control host (`<prefix>/bin`), or on any machine that reaches `ADDR`. It needs `FLAME_URL` and `FLAME_API_TOKEN` and nothing else | `cmd/flame/main.go`, `internal/cli/root.go:Main` |
| **flamed** | The control plane under the user unit `flamed.service` (or the system unit, with root): waits for the stores, migrates, serves, restarts after any exit. Listens on `FLAME_LISTEN` (`ADDR:7700`); its metrics listener stays on loopback. Installed by `install-control.sh --user --listen ADDR:PORT --s3-bind ADDR` | `deploy/install/install-control.sh`, `deploy/systemd/user/flamed.service`, `deploy/systemd/control.env.example`, `cmd/flamed/main.go:run` |
| **Postgres** | The Compose service `postgres`, published on `127.0.0.1` only: no other host can reach it, and nothing but `flamed` dials it | `deploy/compose/compose.yaml:postgres`, `deploy/install/flame-stack` |
| **Object store** | The Compose service `seaweedfs`, its S3 port published on `FLAME_S3_BIND` (`ADDR`) only; the master, volume and filer ports stay on the Compose network | `deploy/compose/compose.yaml:seaweedfs`, `deploy/systemd/user/flamed-stack.service` |
| **flame-agent** | One per node under the system unit `flame-agent.service`, as root (the jailer needs it). Installed by `install-node.sh`, which enables the unit only after `flame preflight --jailed --remote` has passed against `ADDR` | `deploy/install/install-node.sh`, `deploy/systemd/flame-agent.service`, `internal/agent/node.go:Node` |
| **microVM** | One Firecracker VMM per attempt under the jailer (uid 64000), with no network device: a guest reaches nothing on either host's network | `internal/vmm/firecracker/sdk_linux.go:SDKRunner`, `cmd/flame-init/main.go` |

## Arrows

| Arrow | From → to | Protocol, direction | Carried by |
|---|---|---|---|
| (1) | flame → flamed | HTTP/JSON to `http://ADDR:7700` with the API token; the CLI dials. Every route of containers.md's arrow (4) | `internal/httpapi/client.go:Client`, `internal/cli/root.go:Main` |
| (2) | flame → Object store | plain HTTP to `http://ADDR:38333` through signed URLs; the CLI dials. `flame image push` sends the kernel and rootfs this way, so the image crosses the network once per cluster | `internal/cli/jobs.go:uploadBlob`, `internal/cli/jobs.go:fetch`, `internal/cli/probe.go:signedRoundTrip` |
| (3) | flame-agent → flamed | HTTP/JSON to `http://ADDR:7700` with the join token; the agent dials. Register, a heartbeat every two seconds, long-polled claims, uploads, complete, release, deregister. When no heartbeat has been accepted for 8 s the agent kills its VMs by itself; `flamed` expires the session after 10 s | `internal/agent/ports.go:ControlPlane`, `internal/httpapi/client.go:Client.Claim`, `internal/agent/node.go:Node.selfFenceWatch` |
| (4) | flame-agent → Object store | plain HTTP to `http://ADDR:38333` through signed URLs; the agent dials. GET the image and inputs into its cache; PUT outputs, log segments and the outcome | `internal/httpapi/transfer.go:Transfer.Get`, `internal/httpapi/transfer.go:Transfer.Put` |
| (5) | flamed → Postgres | SQL over loopback (`FLAME_PG_URL`, `127.0.0.1:35432`), on the control host only | `internal/pgstore/pgstore.go:Open` |
| (6) | flamed → Object store | the S3 API with the access and secret keys, to `FLAME_S3_ENDPOINT`: the same listener agents use, dialed from the control host itself. URLs are signed locally for `FLAME_S3_ADVERTISED_ENDPOINT` | `internal/objstore/s3.go:NewS3`, `internal/objstore/s3.go:S3.PresignPut` |
| (7) | flame-agent → microVM | execs the pinned Firecracker under the jailer in the attempt's cgroup, on the node only | `internal/vmm/firecracker/sdk_linux.go:SDKRunner.Run` |

## What checks this

`flame preflight --remote`, run on a node before its agent is enabled, checks arrows (3)
and (4) from where the agent will run: the advertised URL resolves and answers, the address
signed URLs name is one this host can dial (`internal/cli/probe.go:storeAddress`: judged
by the addresses the name resolves to here, so not a loopback address or an alias of one
behind a remote `flamed`, and not a name that does not resolve), and a signed
PUT then GET goes through it. `make demo-cluster` then holds the picture as drawn, on two
real hosts: the listeners on the control host, what the agents and the CLI dialed as far
as it was observed (an nftables table on the node host records the agents' slice from
before the first agent starts, and the CLI's cgroup), that Postgres' port refuses the node
host, that no agent listens at the instants sampled and that no new IPv4 flow from the
control host reached the node host. Its rows, with what is and is not observed, are in [docs/knowledge/demo-oracles.md](../knowledge/demo-oracles.md), "Cluster".
