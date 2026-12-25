# flame-agent: components

Inside the node agent: its loops, the attempt worker, and the three ports it owns
(`ControlPlane`, `Transfer`, `vmm.Runner`) with the adapters behind them. Node local state
is left out of the picture to keep it readable; which component touches which file is in
the table at the end. Notation and upkeep: [README.md](README.md).

Checked against the code at `14582dd` (2026-12-25).

## Diagram

```mermaid
flowchart TB
  flamed["<b>flamed</b><br/>[Container]"]
  s3[("<b>Object store</b><br/>[Container]")]
  subgraph fa["flame-agent [Container]"]
    cp["<b>ControlPlane client</b><br/>[httpapi.Client, behind agent.ControlPlane]"]
    tr["<b>Transfer</b><br/>[httpapi.Transfer, behind agent.Transfer]"]
    session["<b>Session</b><br/>[agent: Node.Run, heartbeatLoop, selfFenceWatch]<br/>register, beat, fence, drain, deregister"]
    claim["<b>Claim loop</b><br/>[agent: claimLoop]<br/>one claim_id until answered"]
    cache["<b>Blob cache</b><br/>[agent: BlobCache]<br/>verified by digest, pinned while in use"]
    worker["<b>Attempt worker</b><br/>[agent: runGrant, RunAttempt]<br/>one goroutine per attempt: stage, run,<br/>collect, upload, live logs, Complete"]
    cg["<b>cgroups</b><br/>[vmm/cgroup]<br/>attempt cgroups, sweep, attempt guards"]
    runner["<b>Runner</b><br/>[vmm/firecracker]<br/>boots one VM, takes a slot; jailed by default"]
  end
  guard["<b>attempt guard</b><br/>[Container: /bin/sh]"]
  vm["<b>microVM</b><br/>[Container]"]

  session -->|"(1) start, stop"| claim
  session -->|"(2) stop, self-fence, drain"| worker
  claim -->|"(3) one per grant"| worker
  session -->|"(4)"| cp
  claim -->|"(5)"| cp
  worker -->|"(6)"| cp
  worker -->|"(7)"| tr
  cache -->|"(8) GET"| tr
  cp -->|"(9) HTTP/JSON"| flamed
  tr -->|"(10) signed URLs"| s3
  worker -->|"(11) Acquire, Release"| cache
  worker -->|"(12) Run"| runner
  worker -->|"(13)"| cg
  session -->|"(14) sweep"| cg
  runner -->|"(15)"| cg
  runner -->|"(16) exec, console"| vm
  cg -->|"(17) start"| guard

  classDef container fill:#1168bd,stroke:#0b4884,color:#fff
  classDef component fill:#85bbf0,stroke:#5d82a8,color:#000
  classDef store fill:#438dd5,stroke:#2e6295,color:#fff
  class flamed,guard,vm container
  class cp,tr,session,claim,cache,worker,cg,runner component
  class s3 store
```

<!-- c4-text: diagrams/agent-components.py -->
```text
          ┌──────────────────────┐                                ┌──────────────────────────┐
          │ flamed               │                                │ Object store             │
          │ [Container]          │                                │ [Container]              │
          └──────────────────────┘                                └──────────────────────────┘
                    ▲                                                           ▲
╔═══════════════════╪═════════ flame-agent [Container] ═════════════════════════╪══════════════════╗
║                   │(9) HTTP/JSON                                              │(10) signed URLs  ║
║                   │                                                           │                  ║
║ ┌─────────────────┴────────────────────────┐                  ┌───────────────┴──────────────┐   ║
║ │ ControlPlane client                      │                  │ Transfer                     │   ║
║ │ [httpapi.Client, behind                  ┤◀─────────────┘   │ [httpapi.Transfer, behind    │   ║
║ │ agent.ControlPlane]                      │              │   │ agent.Transfer]              │   ║
║ └──────────────────────────────────────────┘              │   └──────────────────────────────┘   ║
║         ▲                             ▲                   │      ▲                ▲              ║
║         │(4)                          │(5)                │      │                │(8) GET       ║
║         │                             │                   │      │                │              ║
║ ┌───────┴────────────────┐      ┌─────┴──────────────┐    │      │  ┌─────────────┴──────────┐   ║
║ │ Session                │ (1)  │ Claim loop         │    │      │  │ Blob cache             │   ║
║ │ [agent: Node.Run,      ├─────▶│ [agent: claimLoop] │    │      │  │ [agent: BlobCache]     │   ║
║ │ heartbeatLoop,         │      │ one claim_id until │    │      │  │ verified by digest,    │   ║
║ │ selfFenceWatch]        │      │ answered           │    │      │  │ pinned while in use    │   ║
║ │ register, beat, fence, │      └─────────┬──────────┘    │      │  └────────────────────────┘   ║
║ │ drain, deregister      │                │               │(6)   │(7)                 ▲          ║
║ └───┬─────────┬──────────┘                │(3)            │      │                    │          ║
║     │         │                           │               │      │                    │          ║
║     │         │                           ▼               │      │                    │          ║
║     │         │             ┌─────────────────────────────┴──┐   │                    │          ║
║     │         │ (2)         │ Attempt worker                 │   │                    │          ║
║     │         └────────────▶│ [agent: runGrant, RunAttempt]  ├───┘                    │          ║
║     │                       │ one goroutine per attempt:     │                        │          ║
║     │(14) sweep             │ stage, run, collect, upload,   ├────────────────────────┘          ║
║     │                       │ live logs, Complete            │    (11) Acquire, Release          ║
║     │                (13)   └───┬─────────────┬──────────────┘                                   ║
║     │             ┌─────────────┘             │(12) Run                                          ║
║     ▼             ▼                           ▼                                                  ║
║ ┌────────────────────────┐      ┌────────────────────────────┐                                   ║
║ │ cgroups                │ (15) │ Runner                     │                                   ║
║ │ [vmm/cgroup]           │◀─────┤ [vmm/firecracker]          │                                   ║
║ │ attempt cgroups,       │      │ boots one VM, takes a      │                                   ║
║ │ sweep, attempt guards  │      │ slot; jailed by default    │                                   ║
║ └───────────┬────────────┘      └─────────────┬──────────────┘                                   ║
╚═════════════╪═════════════════════════════════╪══════════════════════════════════════════════════╝
              │(17) start                       │(16) exec, console
              ▼                                 ▼
  ┌────────────────────────┐      ┌────────────────────────────┐
  │ attempt guard          │      │ microVM                    │
  │ [Container: /bin/sh]   │      │ [Container]                │
  └────────────────────────┘      └────────────────────────────┘
```

`internal/agent` owns `ControlPlane` and `Transfer` (`internal/agent/ports.go`) and uses
`vmm.Runner`; the adapters live in `internal/httpapi` and `internal/vmm/firecracker`, and
`cmd/flame-agent` wires them in. Nothing in `internal/agent` imports an adapter
(`agent_work/scripts/check-imports.sh`). Every timer in the agent reads its injected
`Clock` (`internal/agent/clock.go`).

## Boxes

| Box | What it stands for | In the code |
|---|---|---|
| **flamed** | The control plane container | `internal/httpapi/server.go:NewServer` |
| **Object store** | The bucket container | `compose.yaml:seaweedfs` |
| **ControlPlane client** | `flamed` as the agent sees it: register, heartbeat, claim, uploads, complete, release, deregister, each with a finite deadline | `internal/agent/ports.go:ControlPlane`, `internal/httpapi/client.go:Client` |
| **Transfer** | Bytes through signed URLs; never sees a credential | `internal/agent/ports.go:Transfer`, `internal/httpapi/transfer.go:Transfer` |
| **Session** | The agent's life: identity, leftover sweep, register, the heartbeat loop and self-fence watch, drain on SIGTERM or on `flamed`'s request, deregister | `internal/agent/node.go:Node.Run`, `internal/agent/node.go:Node.register`, `internal/agent/node.go:Node.heartbeatLoop`, `internal/agent/node.go:Node.beat`, `internal/agent/node.go:Node.selfFenceWatch`, `internal/agent/node.go:Node.drain` |
| **Claim loop** | Asks for work while there is free capacity and no drain; repeats one `claim_id` until it is answered | `internal/agent/node.go:Node.claimLoop`, `internal/agent/node.go:Node.start` |
| **Blob cache** | Content-addressed cache: coalesced fetches, size reserved before fetching, SHA-256 verified, pinned while in use, capped; with the jailer on, every entry is mode 0440 to the jail's group (`ShareWithGroup`), so the runner hard-links the kernel and rootfs into the chroot instead of copying them (PLAN.md D36) | `internal/agent/cache.go:BlobCache`, `internal/agent/cache.go:BlobCache.Acquire`, `internal/agent/cache.go:BlobCache.Release`, `internal/agent/cache.go:BlobCache.ShareWithGroup` |
| **Attempt worker** | One goroutine per grant: stage (blobs, drives), run, collect and classify, upload, `Complete`; live log segments uploaded while the VM runs | `internal/agent/node.go:Node.runGrant`, `internal/agent/attempt.go:RunAttempt`, `internal/agent/node.go:Node.upload`, `internal/agent/node.go:Node.startLiveLogs`, `internal/agent/logcap.go` |
| **cgroups** | The agent's cgroup root, one child per attempt, the startup sweep, and the guard per attempt | `internal/vmm/cgroup/cgroup_linux.go:Root`, `internal/vmm/cgroup/cgroup_linux.go:Root.Sweep`, `internal/vmm/cgroup/guard_linux.go:Root.StartGuard` |
| **Runner** | `vmm.Runner` for Firecracker: the SDK launcher (default) or the config-file launcher, each taking a VM slot, under the jailer unless `flame-agent` was told `--jailer=off` (PLAN.md D36; the agent checks the jailer at start: root, present, pinned digest) | `internal/vmm/vmm.go:Runner`, `internal/vmm/firecracker/sdk_linux.go:SDKRunner.Run`, `internal/vmm/firecracker/config_linux.go:Runner.Run`, `internal/vmm/slots/slots_linux.go:Acquire`, `internal/vmm/firecracker/jail_linux.go:Jail`, `cmd/flame-agent/startup_linux.go:resolveJailer` |
| **attempt guard** | As in [containers.md](containers.md) | `internal/vmm/cgroup/guard_linux.go:guardScript` |
| **microVM** | As in [containers.md](containers.md) | `cmd/flame-init/main.go` |

## Arrows

| Arrow | From → to | What it carries | Carried by |
|---|---|---|---|
| (1) | Session → Claim loop | starts it after registering; stops it on SIGTERM, a drain request or a fence | `internal/agent/node.go:Node.Run` |
| (2) | Session → Attempt worker | cancels an attempt `flamed` named in a heartbeat reply (stop), or every attempt when no heartbeat has been accepted for the self-fence time; on drain waits for them up to the deadline, then kills the rest, each of which hands itself back (arrow (6)) | `internal/agent/node.go:Node.beat`, `internal/agent/node.go:Node.selfFenceWatch`, `internal/agent/node.go:Node.drain`, `internal/agent/node.go:Node.killAll` |
| (3) | Claim loop → Attempt worker | one goroutine per grant | `internal/agent/node.go:Node.start` |
| (4) | Session → ControlPlane client | Register, Heartbeat, Deregister | `internal/httpapi/client.go:Client.Register`, `internal/httpapi/client.go:Client.Heartbeat`, `internal/httpapi/client.go:Client.Deregister` |
| (5) | Claim loop → ControlPlane client | Claim | `internal/httpapi/client.go:Client.Claim` |
| (6) | Attempt worker → ControlPlane client | Uploads (signed PUT URLs for its own prefix, each with a signed HEAD of the same key), Complete; Release when it was stopped during a drain | `internal/httpapi/client.go:Client.Uploads`, `internal/httpapi/client.go:Client.Complete`, `internal/httpapi/client.go:Client.Release`, `internal/agent/node.go:Node.reportStoppedReason` |
| (7) | Attempt worker → Transfer | create-if-absent PUTs: `output.tar`, log segments, `outcome.json` last; a 412 is followed by the signed HEAD (same size: its own earlier write; different: `artifact_conflict`, PLAN.md D32) | `internal/agent/node.go:Node.upload`, `internal/agent/node.go:Node.sameObject`, `internal/httpapi/transfer.go:Transfer.Put`, `internal/httpapi/transfer.go:Transfer.Head` |
| (8) | Blob cache → Transfer | GETs of kernel, rootfs and input blobs | `internal/agent/cache.go:BlobCache.Acquire`, `internal/httpapi/transfer.go:Transfer.Get` |
| (9) | ControlPlane client → flamed | HTTP/JSON with the join token; the agent dials ([containers.md](containers.md) arrow (6)) | `internal/httpapi/client.go:Client` |
| (10) | Transfer → Object store | plain HTTP to signed URLs ([containers.md](containers.md) arrow (7)) | `internal/httpapi/transfer.go:Transfer` |
| (11) | Attempt worker → Blob cache | pins each blob of the grant for the attempt's life | `internal/agent/cache.go:BlobCache.Acquire`, `internal/agent/cache.go:BlobCache.Release` |
| (12) | Attempt worker → Runner | `Run` with the kernel, rootfs, drives and console writer; a kill cause through the context | `internal/agent/attempt.go:RunAttempt`, `internal/vmm/vmm.go:Spec` |
| (13) | Attempt worker → cgroups | starts the attempt's guard and releases it after removing the attempt directory | `internal/agent/node.go:Node.guardAttempt`, `cmd/flame-agent/main_linux.go:run` (`Guard`) |
| (14) | Session → cgroups | kills and removes leftovers of a previous life before registering | `internal/vmm/cgroup/cgroup_linux.go:Root.Sweep` |
| (15) | Runner → cgroups | creates the attempt's cgroup, starts the VMM in it, kills through `cgroup.kill` | `internal/vmm/cgroup/cgroup_linux.go:Root.Create`, `internal/vmm/cgroup/cgroup_linux.go:Group.Kill` |
| (16) | Runner → microVM | execs Firecracker (and the jailer), reads the console from its stdout | `internal/vmm/firecracker/sdk_linux.go:SDKRunner.Run`, `internal/vmm/firecracker/config_linux.go:Runner.Run` |
| (17) | cgroups → attempt guard | starts `/bin/sh` with the guard script, in its own session | `internal/vmm/cgroup/guard_linux.go:startGuard` |

## Node local state, by component

| Component | What it touches under the state directory or on the host | In the code |
|---|---|---|
| Session | `node_id`, `session_id` (written before Register: the new session, then the ones that may still be live, PLAN.md 2.4), the `lock` flock; empties `attempts/` at start | `internal/agent/node.go:Node.identity`, `internal/agent/node.go:Node.register`, `internal/agent/node_linux.go:lockStateDir` |
| Blob cache | `cache/<sha256>` | `internal/agent/cache.go:NewBlobCache` |
| Attempt worker | `attempts/<attempt_id>/`: input and output drives, console spool, launcher files | `internal/agent/attempt.go:BuildInputDrive`, `internal/agent/logcap.go` |
| Runner | a slot lock in `/run/lock/flamethrower-vm-slots/` per VM | `internal/vmm/slots/slots_linux.go:Acquire` |
| cgroups | `agent-<name>/attempt-<attempt_id>` under the cgroup root; the root's lock in `/run/lock/flamethrower-agent-cgroups/` | `internal/vmm/cgroup/guard_linux.go:AttemptName`, `internal/agent/node_linux.go:LockCgroupRoot` |
