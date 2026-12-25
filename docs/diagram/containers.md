# Containers

The processes and stores that make up Flamethrower, and every connection between them.
[context.md](context.md) is the level above; [flamed-components.md](flamed-components.md)
and [agent-components.md](agent-components.md) open the two services. The operator's tools
that reach the stores directly, without `flamed`, are drawn apart in
[operator-paths.md](operator-paths.md). Which host each container runs on in an installed
cluster, and what crosses the network between hosts, is in [deployment.md](deployment.md). Notation and upkeep: [README.md](README.md).

Checked against the code at `14582dd` (2026-12-25).

## Diagram

```mermaid
flowchart TB
  submitter["<b>Submitter</b><br/>[Person]<br/>submits jobs, reads results"]
  operator["<b>Operator</b><br/>[Person]<br/>operates flamed and nodes"]
  subgraph ft["Flamethrower"]
    flame["<b>flame</b><br/>[Container: Go CLI]<br/>jobs, images, nodes, top"]
    flamed["<b>flamed</b><br/>[Container: Go service]<br/>API, reaper, Decide,<br/>rebuild, offline GC"]
    pg[("<b>Postgres</b><br/>[postgres:17]<br/>queue, leases, membership")]
    s3[("<b>Object store</b><br/>[S3 API; SeaweedFS]<br/>the durable record: specs, results,<br/>blobs, outcomes, outputs, logs")]
    subgraph node["Node host: one per node; nothing dials it"]
      agent["<b>flame-agent</b><br/>[Container: Go daemon]<br/>claim loop, blob cache, VM runner"]
      guard["<b>attempt guard</b><br/>[/bin/sh, one per attempt]<br/>cleans up if the agent dies"]
      vm["<b>microVM</b><br/>[Firecracker VMM + guest]<br/>kernel, read-only rootfs,<br/>flame-init as PID 1, no network"]
      local[("<b>Node local state</b><br/>[files, cgroups, flocks]<br/>state dir, blob cache, attempt dirs,<br/>cgroups, VM slot locks")]
    end
  end

  submitter -->|"(1)"| flame
  operator -->|"(2)"| flame
  operator -->|"(3) GET /metrics"| flamed
  flame -->|"(4) HTTP/JSON, API token"| flamed
  flame -->|"(5) signed URLs"| s3
  agent -->|"(6) HTTP/JSON, join token"| flamed
  agent -->|"(7) signed URLs"| s3
  flamed -->|"(8) SQL over pgx"| pg
  flamed -->|"(9) S3 API, credentials"| s3
  agent -->|"(10) exec, console, cgroup.kill"| vm
  agent -->|"(11) files, flocks, cgroups"| local
  agent -->|"(12) starts, pipe"| guard
  guard -->|"(13) cleanup on agent death"| local
  vm -->|"(14) drives: virtio-blk"| local

  classDef person fill:#08427b,stroke:#052e56,color:#fff
  classDef container fill:#1168bd,stroke:#0b4884,color:#fff
  classDef store fill:#438dd5,stroke:#2e6295,color:#fff
  class submitter,operator person
  class flame,flamed,agent,guard,vm container
  class pg,s3,local store
```

<!-- c4-text: diagrams/containers.py -->
```text
┌─────────────────────────────┐               ┌─────────────────────────────┐
│ Submitter                   │               │ Operator                    │
│ [Person]                    │               │ [Person]                    │
│ submits jobs, reads results │               │ operates flamed and nodes   │
└───────────┬─────────────────┘               └───┬─────────────────┬───────┘
            │                                     │(2)              │
            │(1)    ┌─────────────────────────────┘                 │(3) GET /metrics
            ▼       ▼                                               ▼
┌────────────────────────────┐              ┌────────────────────────────┐       ┌─────────────────┐
│ flame                      │ (4) HTTP/JSON│ flamed                     │ (8)   │ Postgres        │
│ [Container: Go CLI]        ├─────────────▶│ [Container: Go service]    ├──────▶│ [postgres:17]   │
│ jobs, images, nodes, top   │              │ API, reaper, Decide,       │ SQL   │ queue, leases,  │
└───────┬────────────────────┘              │ rebuild, offline GC        │       │ membership      │
                                            └───────┬────────────────────┘       └─────────────────┘
        │                                           │                   ▲
        │                                           │(9) S3 API, keys   │
        │                                           ▼                   │
        │                           ┌────────────────────────────┐      │
        │ (5) signed URLs           │ Object store               │      │
        └──────────────────────────▶│ [S3 API; SeaweedFS]        │      │
                                    │ the durable record:        │      │ (6) HTTP/JSON
                                    │ specs, results, blobs,     │      │
                                    │ outcomes, outputs, logs    │      │
                                    └───────────▲────────────────┘      │
                                                │                       │
                                                │(7) signed URLs        │
                                                │                       │
╔══ Node host: one per node; nothing dials it ══╪═══════════════════════╪══════╗
║                                               │                       │      ║
║   ┌──────────────────────────┐        ┌───────┴────────────────────┐  │      ║
║   │ attempt guard            │  (12)  │ flame-agent                │  │      ║
║   │ [/bin/sh, one per        │◀───────┤ [Container: Go daemon]     ├──┘      ║
║   │ attempt]                 │        │ claim loop, blob cache,    │         ║
║   │ cleans up if the agent   │        │ VM runner                  │         ║
║   │ dies                     │        └───┬─────────────┬──────────┘         ║
║   └─────────┬────────────────┘ (11)       │             │                    ║
║             │(13)       ┌─────────────────┘             │(10)                ║
║             ▼           ▼                               ▼                    ║
║   ┌──────────────────────────┐        ┌────────────────────────────┐         ║
║   │ Node local state         │        │ microVM                    │         ║
║   │ [files, cgroups, flocks] │  (14)  │ [Firecracker VMM + guest]  │         ║
║   │ state dir, blob cache,   │◀───────┤ kernel, read-only rootfs,  │         ║
║   │ attempt dirs, cgroups,   │        │ flame-init as PID 1,       │         ║
║   │ VM slot locks            │        │ no network                 │         ║
║   └──────────────────────────┘        └────────────────────────────┘         ║
╚══════════════════════════════════════════════════════════════════════════════╝
```

An arrow points from the side that opens the connection, starts the process or makes the
call. Nothing dials a node: every connection between hosts starts at an agent or the CLI.
Only `flamed` holds the Postgres URL and the object-store keys in normal operation; agents
and the CLI reach the bucket through URLs `flamed` signs, each for one key and one method
(PLAN.md section 3.1). The exceptions are operator tools, in
[operator-paths.md](operator-paths.md).

## Boxes

| Box | What it stands for | In the code |
|---|---|---|
| **Submitter** | Someone running work on the cluster | `internal/cli/jobs.go:jobCmd`, `internal/cli/image.go:imageCmd` |
| **Operator** | Someone running the services and nodes | `cmd/flamed/main.go:run`, `internal/cli/nodes.go:nodeCmd` |
| **flame** | The CLI, `bin/flame`: jobs, images, nodes, `top`, `gc`, `preflight`, `run-local`, `debug` | `cmd/flame/main.go`, `internal/cli/root.go:Main` |
| **flamed** | The control plane, `bin/flamed`: subcommands `serve` (API, reaper, metrics; one instance, under the shared serve lock), `migrate`, `rebuild`, `gc`. Installed, it runs under a systemd unit (system or `--user`) that waits for the stores' health checks, migrates, serves, and restarts it after any exit (PLAN.md D39) | `cmd/flamed/main.go:run`, `internal/control/service.go:Service`, `internal/httpapi/server.go:Server`, `deploy/systemd/flamed.service`, `deploy/systemd/user/flamed.service`, `deploy/install/install-control.sh` |
| **Postgres** | Live and cached data: `meta`, `nodes`, `sessions`, `jobs`, `attempts`, `job_events` (PLAN.md section 3.2). Development: the shared Compose service on port 25432. Installed: the production Compose project (`flamethrower-prod` by default) on loopback port 35432, password from `control.env`, started by `flamed-stack.service` through `flame-stack` | `compose.yaml:postgres`, `deploy/compose/compose.yaml:postgres`, `deploy/install/flame-stack`, `deploy/systemd/flamed-stack.service`, `internal/pgstore/migrations`, `internal/pgstore/queries/queries.sql` |
| **Object store** | One bucket under a prefix, the durable record (PLAN.md section 3.1); SeaweedFS's S3 gateway. Development: the shared Compose service on port 28333 (S3 identity inline in `compose.yaml`). Installed: the production Compose project, the S3 port only published, on the address nodes dial (`--s3-bind`, port 38333), identity and volume sizing from `control.env` | `compose.yaml:seaweedfs`, `deploy/compose/compose.yaml:seaweedfs`, `internal/domain/keys.go:SpecKey`, `internal/domain/keys.go:ResultKey` |
| **flame-agent** | One per node, `bin/flame-agent`; as a systemd unit or by hand. Installed by `install-node.sh` (PLAN.md D35) with the pinned Firecracker, jailer and kernel under `/opt/flamethrower`, its unit enabled only after `flame preflight --jailed --remote` passes | `cmd/flame-agent/main_linux.go:run`, `internal/agent/node.go:Node`, `deploy/systemd/flame-agent.service`, `deploy/install/install-node.sh` |
| **attempt guard** | A `/bin/sh` process per attempt, in its own session, that outlives the agent | `internal/vmm/cgroup/guard_linux.go:guardScript`, `internal/vmm/cgroup/guard_linux.go:startGuard` |
| **microVM** | One Firecracker VMM per attempt (under the jailer unless the agent runs `--jailer=off`, PLAN.md D36) and its guest: kernel, read-only rootfs, `flame-init` as PID 1, no network device | `internal/vmm/firecracker/sdk_linux.go:SDKRunner`, `internal/vmm/firecracker/config_linux.go:Runner`, `cmd/flame-init/main.go`, `images/build-images.sh` |
| **Node local state** | The state directory (`node_id`, `session_id`, `lock`, `cache/`, `attempts/<id>/`), the agent's cgroup subtree (`agent-<name>/attempt-<id>`), the VM slot locks in `/run/lock/flamethrower-vm-slots/` and the cgroup-root locks in `/run/lock/flamethrower-agent-cgroups/` | `cmd/flame-agent/main_linux.go:run` (`--state-dir`, `--cgroup-root`), `internal/vmm/cgroup/cgroup_linux.go:DefaultRoot`, `internal/vmm/slots/slots_linux.go:DefaultDir` |

The double line is a node host's boundary: `flame-agent` and what it starts run on every
node; `flamed`, Postgres and the object store run once, on the control host
(`compose.yaml` for the shared development stores, `deploy/compose/compose.yaml` for an
installed control plane). The installers and units change how these processes are started
and supervised, not what connects to what: no box or arrow is added by them.

## Arrows

| Arrow | From → to | Protocol, direction | Carried by |
|---|---|---|---|
| (1) | Submitter → flame | runs `flame image push`, `flame job submit`, `wait`, `get`, `ls`, `history`, `logs -f`, `result`, `cancel` | `internal/cli/jobs.go:submitCmd`, `internal/cli/jobs.go:resultCmd`, `internal/cli/jobs.go:logsCmd`, `internal/cli/image.go:imageCmd` |
| (2) | Operator → flame | runs `flame node ls`, `drain`, `evict`, `flame top`, `flame gc` (report), `flame preflight` | `internal/cli/nodes.go:nodeCmd`, `internal/cli/top.go:topCmd`, `internal/cli/gc.go:gcCmd`, `internal/cli/local_linux.go:preflightCmd` |
| (3) | Operator → flamed | HTTP `GET /metrics` (Prometheus text) on its own listener, `127.0.0.1:27790` by default, no token; the operator's scraper dials. The operator also starts `flamed` and its subcommands | `GET /metrics`, `cmd/flamed/metrics.go:startMetrics`, `internal/telemetry/telemetry.go:New` |
| (4) | flame → flamed | HTTP/JSON to `flamed`'s advertised URL (`FLAME_URL`, default `127.0.0.1:7700`), `Authorization: Bearer` with `FLAME_API_TOKEN`; the CLI dials. Routes: `PUT /v1/jobs/{job_id}`, `POST /v1/jobs/{job_id}/cancel`, `GET /v1/jobs`, `GET /v1/jobs/{job_id}`, `GET /v1/jobs/{job_id}/events`, `GET /v1/jobs/{job_id}/result`, `GET /v1/jobs/{job_id}/attempts/{attempt_id}/logs`, `GET /v1/nodes`, `POST /v1/nodes/{node_id}/drain`, `POST /v1/nodes/{node_id}/evict`, `GET /v1/status`, `GET /v1/gc`, `POST /v1/blobs/uploads`, `PUT /v1/images/{name}/tags/{tag}`, `GET /v1/images/{name}/tags/{tag}`, and `GET /v1/healthz` (no token; `preflight --remote`) | `internal/httpapi/client.go:Client`, `internal/httpapi/server.go:NewServer`, `internal/cli/local_linux.go:remoteRows` |
| (5) | flame → Object store | plain HTTP to the advertised S3 endpoint through URLs `flamed` signed, no credentials; the CLI dials. PUT blobs it pushes (image files, job inputs, the preflight probe); GET `result.json`, `output.tar` and log segments | `internal/cli/jobs.go:uploadBlob`, `internal/cli/jobs.go:fetch`, `internal/cli/jobs.go:followLogs`, `internal/cli/probe.go:signedRoundTrip` |
| (6) | flame-agent → flamed | HTTP/JSON to `flamed`'s advertised URL, `Authorization: Bearer` with `FLAME_JOIN_TOKEN`; the agent dials, nothing dials the node. Routes: `PUT /v1/nodes/{node_id}/sessions/{session_id}`, `POST /v1/sessions/{session_id}/heartbeats`, `PUT /v1/sessions/{session_id}/claims/{claim_id}`, `POST /v1/attempts/{attempt_id}/uploads`, `POST /v1/attempts/{attempt_id}/complete`, `POST /v1/attempts/{attempt_id}/release`, `DELETE /v1/sessions/{session_id}` | `internal/agent/ports.go:ControlPlane`, `internal/httpapi/client.go:Client.Claim`, `internal/httpapi/client.go:Client.Complete` |
| (7) | flame-agent → Object store | plain HTTP through signed URLs, no credentials; the agent dials. GET the blobs its grant names (kernel, rootfs, inputs); create-if-absent PUT (`If-None-Match: *` signed in) of `output.tar`, log segments and, last, `outcome.json` under its own attempt prefix; a signed HEAD of the same key after a 412 (PLAN.md 2.3) | `internal/httpapi/transfer.go:Transfer.Get`, `internal/httpapi/transfer.go:Transfer.Put`, `internal/httpapi/transfer.go:Transfer.Head`, `internal/agent/cache.go:BlobCache.Acquire`, `internal/agent/node.go:Node.upload` |
| (8) | flamed → Postgres | SQL over a `pgx` pool (`FLAME_PG_URL`), queries generated by sqlc, goose migrations; session-level advisory locks: shared for `serve`, exclusive for `gc --delete`. `flamed` dials; nothing else does in normal operation | `internal/pgstore/pgstore.go:Open`, `internal/pgstore/pgstore.go:Store.Migrate`, `internal/pgstore/rebuild.go:Store.HoldServeLock`, `internal/pgstore/rebuild.go:Store.HoldMaintenanceLock` |
| (9) | flamed → Object store | the S3 API with the access and secret keys (`aws-sdk-go-v2`): create-if-absent (`If-None-Match`), `If-Match` replace of image tags, get, head, list; signs URLs locally with no call; deletes only in `flamed gc --delete` | `internal/objstore/s3.go:NewS3`, `internal/objstore/s3.go:S3.CreateIfAbsent`, `internal/objstore/s3.go:S3.ReplaceIfMatch`, `internal/objstore/s3.go:S3.PresignPut`, `internal/objstore/s3.go:S3.PresignHead`, `internal/objstore/s3.go:S3.Delete`, `internal/objstore/control.go:ForControl` |
| (10) | flame-agent → microVM | execs the Firecracker binary by path inside the attempt's cgroup with a parent-death signal: the SDK launcher over an API socket in the attempt directory, or `--no-api --config-file`; reads the serial console from the VMM's stdout pipe; kills through `cgroup.kill` | `internal/agent/attempt.go:RunAttempt`, `internal/vmm/firecracker/sdk_linux.go:SDKRunner.Run`, `internal/vmm/firecracker/config_linux.go:Runner.Run` |
| (11) | flame-agent → Node local state | files and flocks in the state directory; blob cache files; per-attempt directories with the input and output drives, log spool and launcher files; creates and sweeps attempt cgroups; takes a VM slot lock per VM and a lock on its cgroup root | `internal/agent/node.go:Node.identity`, `internal/agent/node_linux.go:lockStateDir`, `internal/agent/node_linux.go:LockCgroupRoot`, `internal/agent/cache.go:NewBlobCache`, `internal/agent/attempt.go:BuildInputDrive`, `internal/vmm/cgroup/cgroup_linux.go:Root.Sweep`, `internal/vmm/slots/slots_linux.go:Acquire` |
| (12) | flame-agent → attempt guard | starts one guard per attempt and keeps the write end of its stdin pipe: a line stands it down, EOF (the agent died) sets it to work | `internal/agent/node.go:Node.guardAttempt`, `internal/vmm/cgroup/guard_linux.go:Root.StartGuard`, `internal/vmm/cgroup/guard_linux.go:Guard.Release` |
| (13) | attempt guard → Node local state | on EOF: `cgroup.kill`, rmdir of the attempt cgroup retried until it is gone, then removal of the attempt directory | `internal/vmm/cgroup/guard_linux.go:guardScript` |
| (14) | microVM → Node local state | the VMM opens the kernel and the rootfs (read-only, shared) from the blob cache (jailed: through hard links in its chroot under the attempt directory) and the two drives from the attempt directory as virtio-blk devices; the guest reads `/dev/vdb` and writes `/dev/vdc` | `internal/vmm/vmm.go:Spec`, `internal/vmm/firecracker/config_linux.go:Runner.writeConfig`, `cmd/flame-init/main.go:inputDev`, `cmd/flame-init/main.go:outputDev` |
