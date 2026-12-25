# flamed: components

Inside the control plane: which package serves which route, which part decides, and how
each reaches the two stores. The commit rule's path through these parts, step by step, is
in [commit-rule.md](commit-rule.md). Notation and upkeep: [README.md](README.md).

Checked against the code at `14582dd` (2026-12-25).

## Diagram

```mermaid
flowchart TB
  operator["<b>Operator</b><br/>[Person]"]
  cli["<b>flame</b><br/>[Container: CLI]"]
  agent["<b>flame-agent</b><br/>[Container]"]
  subgraph flamed["flamed [Container]"]
    metrics["<b>Metrics exporter</b><br/>[internal/telemetry]<br/>Prometheus text"]
    api["<b>HTTP API</b><br/>[internal/httpapi: Server]<br/>/v1 routes, tokens, 429s"]
    uc["<b>Use cases</b><br/>[internal/control: Service]<br/>Submit, Register, Heartbeat, Claim,<br/>Uploads, Complete, Decide, Cancel, reads"]
    reaper["<b>Reaper</b><br/>[control: RunReaper, 1 s tick]<br/>leases, sessions, losses,<br/>FINALIZING, ADMITTING, events"]
    maint["<b>Maintenance</b><br/>[control: Rebuild, PlanGC, RunGC]<br/>flamed rebuild, flamed gc"]
    pgs["<b>pgstore</b><br/>[internal/pgstore]<br/>control.Store over pgx and sqlc;<br/>advisory serve and maintenance locks"]
    objs["<b>objstore</b><br/>[internal/objstore]<br/>control.Objects over aws-sdk-go-v2;<br/>presigns URLs"]
  end
  pg[("<b>Postgres</b><br/>[Container]")]
  s3[("<b>Object store</b><br/>[Container]")]

  cli -->|"(1) HTTP/JSON, API token"| api
  agent -->|"(2) HTTP/JSON, join token"| api
  operator -->|"(3) GET /metrics"| metrics
  api -->|"(4) Go calls"| uc
  api -->|"(5) GET /v1/gc: PlanGC"| maint
  metrics -->|"(6) Snapshot"| uc
  reaper -->|"(7) Decide, publish, settleLost"| uc
  uc -->|"(8)"| pgs
  uc -->|"(9)"| objs
  reaper -->|"(10)"| pgs
  reaper -->|"(11)"| objs
  maint -->|"(12)"| pgs
  maint -->|"(13)"| objs
  pgs -->|"(14) SQL, pgx"| pg
  objs -->|"(15) S3 API, keys"| s3

  classDef person fill:#08427b,stroke:#052e56,color:#fff
  classDef container fill:#1168bd,stroke:#0b4884,color:#fff
  classDef component fill:#85bbf0,stroke:#5d82a8,color:#000
  classDef store fill:#438dd5,stroke:#2e6295,color:#fff
  class operator person
  class cli,agent container
  class metrics,api,uc,reaper,maint,pgs,objs component
  class pg,s3 store
```

<!-- c4-text: diagrams/flamed-components.py -->
```text
┌────────────────────────┐    ┌────────────────────┐    ┌──────────────────────┐
│ Operator               │    │ flame              │    │ flame-agent          │
│ [Person]               │    │ [Container: CLI]   │    │ [Container]          │
└───────────┬────────────┘    └─────────┬──────────┘    └─────────┬────────────┘
            │                           │                         │
            │                           │                         │(2)
╔═══════════╪═══════════════════════════╪═════════════════════════╪═════ flamed [Container] ═══════╗
║           │(3) GET /metrics           │(1)          ┌───────────┘                                ║
║           ▼                           ▼             ▼                                            ║
║ ┌──────────────────────┐    ┌────────────────────────────────┐                                   ║
║ │ Metrics exporter     │    │ HTTP API                       │                                   ║
║ │ [internal/telemetry] │    │ [internal/httpapi: Server]     ├────┐                              ║
║ │ Prometheus text      │    │ /v1 routes, tokens, 429s       │    │(5) GET /v1/gc                ║
║ └─────────┬────────────┘    └───────────────┬────────────────┘    │                              ║
║           │ (6) Snapshot                    │                     │                              ║
║           └─────────────────────┐           │(4) Go calls         │                              ║
║                                 ▼           ▼                     │                              ║
║ ┌────────────────────┐      ┌────────────────────────────────┐    │     ┌──────────────────────┐ ║
║ │ pgstore            │      │ Use cases                      │    │     │ objstore             │ ║
║ │ [internal/pgstore] │ (8)  │ [internal/control: Service]    │    │(9)  │ [internal/objstore]  │ ║
║ │ control.Store over │◀─────┤ Submit, Register, Heartbeat,   ├────┼────▶│ control.Objects over │ ║
║ │ pgx and sqlc;      │      │ Claim, Uploads, Complete,      │    │     │ aws-sdk-go-v2;       │ ║
║ │ advisory serve and │      │ Decide, Cancel, reads          │    │     │ presigns URLs        │ ║
║ │ maintenance locks  │      └────────────────────────────────┘    │     │                      │ ║
║ │                    │                      ▲                     │     │                      │ ║
║ │                    │                      │(7)                  │     │                      │ ║
║ │                    │      ┌───────────────┴────────────────┐    │     │                      │ ║
║ │                    │ (10) │ Reaper                         │    │(11) │                      │ ║
║ │                    │◀─────┤ [control: RunReaper, 1 s tick] ├────┼────▶│                      │ ║
║ │                    │      │ leases, sessions, losses,      │    │     │                      │ ║
║ │                    │      │ FINALIZING, ADMITTING, events  │    │     │                      │ ║
║ │                    │      └────────────────────────────────┘    │     │                      │ ║
║ │                    │                                            │     │                      │ ║
║ │                    │      ┌────────────────────────────────┐    │     │                      │ ║
║ │                    │ (12) │ Maintenance                    │    │(13) │                      │ ║
║ │                    │◀─────┤ [control: Rebuild, PlanGC,     ├────┼────▶│                      │ ║
║ │                    │      │ RunGC]                         │    │     │                      │ ║
║ │                    │      │ flamed rebuild, flamed gc      │◀───┘     │                      │ ║
║ └─────────┬──────────┘      └────────────────────────────────┘          └───────────┬──────────┘ ║
║           │                                                                         │            ║
║           │                                                                         │            ║
╚═══════════╪═════════════════════════════════════════════════════════════════════════╪════════════╝
            ▼ (14) SQL, pgx                                         (15) S3 API, keys ▼
  ┌────────────────────┐                                                  ┌──────────────────────┐
  │ Postgres           │                                                  │ Object store         │
  │ [Container]        │                                                  │ [Container]          │
  └────────────────────┘                                                  └──────────────────────┘
```

`cmd/flamed` wires these parts and is not drawn as one: `flamed serve` takes the shared
serve lock, starts the epoch (`Service.Start`), the HTTP API, the reaper goroutine and the
metrics listener; `flamed rebuild` and `flamed gc` run Maintenance with no API serving,
and `gc --delete` holds the exclusive maintenance lock while it deletes. The control
package owns the `Store` and `Objects` interfaces; `pgstore` and `objstore` implement them
and nothing in `internal/control` imports either (`agent_work/scripts/check-imports.sh`).

## Boxes

| Box | What it stands for | In the code |
|---|---|---|
| **Operator** | As in [containers.md](containers.md) | `cmd/flamed/metrics.go:startMetrics` |
| **flame** | The CLI container | `internal/httpapi/client.go:Client` |
| **flame-agent** | The agent container | `internal/agent/ports.go:ControlPlane` |
| **Metrics exporter** | OpenTelemetry meters over a Prometheus registry, read from snapshots | `internal/telemetry/telemetry.go:New`, `internal/telemetry/telemetry.go:Exporter.Handler` |
| **HTTP API** | The `/v1` mux: one handler per route, bearer-token check per route group, body limit, per-request deadline, admission bounds (429) on client routes | `internal/httpapi/server.go:NewServer`, `internal/httpapi/server.go:Server.handle`, `internal/httpapi/admit.go:NewAdmission` |
| **Use cases** | `control.Service`'s request-driven methods: submit, membership, claim, uploads, complete, decide, cancel, reads, snapshot | `internal/control/service.go:Service.Submit`, `internal/control/membership.go:Service.Claim`, `internal/control/service.go:Service.Complete`, `internal/control/service.go:Service.Decide`, `internal/control/snapshot.go:Service.Snapshot` |
| **Reaper** | The time-driven sweeps, one pass per tick (default 1 s, `--reaper-every`) | `internal/control/service.go:Service.RunReaper`, `internal/control/service.go:Service.ReaperTick`, `internal/control/retention.go:Service.pruneEvents` |
| **Maintenance** | Rebuild of the job rows from the bucket, the GC plan and the GC deleter | `internal/control/maintenance.go:Service.Rebuild`, `internal/control/maintenance.go:Service.PlanGC`, `internal/control/maintenance.go:RunGC` |
| **pgstore** | `control.Store`: one short transaction per method, sqlc queries, goose migrations, advisory locks | `internal/pgstore/pgstore.go:Store`, `internal/pgstore/membership.go:Store.DecideIntent`, `internal/pgstore/rebuild.go:Store.HoldServeLock`, `internal/pgstore/queries/queries.sql` |
| **objstore** | `control.Objects` over the S3 SDK: conditional writes, reads, listing, presigning; the adapter translates its types into the control plane's | `internal/objstore/s3.go:S3`, `internal/objstore/control.go:ForControl` |
| **Postgres** | As in [containers.md](containers.md) | `compose.yaml:postgres` |
| **Object store** | As in [containers.md](containers.md) | `compose.yaml:seaweedfs` |

## Arrows

| Arrow | From → to | What it carries | Carried by |
|---|---|---|---|
| (1) | flame → HTTP API | the API-token routes listed in [containers.md](containers.md) arrow (4) | `internal/httpapi/server.go:NewServer` |
| (2) | flame-agent → HTTP API | the join-token routes listed in [containers.md](containers.md) arrow (6) | `internal/httpapi/server.go:Server.register`, `internal/httpapi/server.go:Server.claim`, `internal/httpapi/server.go:Server.complete` |
| (3) | Operator → Metrics exporter | `GET /metrics` on its own listener | `GET /metrics`, `cmd/flamed/metrics.go:startMetrics` |
| (4) | HTTP API → Use cases | Go method calls, one per route | `internal/httpapi/server.go:Server.submit`, `internal/httpapi/server.go:Server.heartbeat`, `internal/httpapi/server.go:Server.uploads`, `internal/httpapi/status.go:Server.status` |
| (5) | HTTP API → Maintenance | `GET /v1/gc` computes the plan and reports it; nothing is deleted through the API | `GET /v1/gc`, `internal/httpapi/gc.go:Server.gcReport` |
| (6) | Metrics exporter → Use cases | reads `Service.Snapshot` at each scrape | `internal/telemetry/telemetry.go:Source`, `cmd/flamed/metrics.go:startMetrics` |
| (7) | Reaper → Use cases | settles lost attempts, republishes FINALIZING jobs, proposes failure decisions for spent jobs | `internal/control/service.go:Service.settleLost`, `internal/control/service.go:Service.finishFinalizing`, `internal/control/service.go:Service.Decide` |
| (8) | Use cases → pgstore | `control.Store`: intents and confirmations, membership, claims, reads | `internal/control/store.go:Store`, `internal/pgstore/pgstore.go:Store.AdmitIntent`, `internal/pgstore/membership.go:Store.Claim` |
| (9) | Use cases → objstore | `control.Objects`: create-if-absent `spec.json` and `result.json`, image tags written create-if-absent or replace-if-match and listed from `images/` with each manifest read (`GET /v1/images`, N4), read `outcome.json`, stream `output.tar` to hash it, head blobs, presign PUTs, GETs and HEADs (a HEAD beside each attempt upload, D32) | `internal/control/service.go:Objects`, `internal/control/service.go:Service.publish`, `internal/control/service.go:Service.verifyOutput`, `internal/control/service.go:Service.PutTag`, `internal/control/images.go:Service.ListImages` |
| (10) | Reaper → pgstore | expire sessions and leases, list unsettled losses, ADMITTING rows past their deadline and orphaned RUNNING jobs; prune and cap `job_events` | `internal/pgstore/membership.go:Store.ExpireSessions`, `internal/pgstore/membership.go:Store.ExpireLeases`, `internal/pgstore/pgstore.go:Store.ExpiredAdmitting`, `internal/pgstore/stats.go:Store.PruneEvents` |
| (11) | Reaper → objstore | reads the `spec.json` of an ADMITTING row past its deadline: present means admit it, absent means drop the row | `internal/control/service.go:Service.sweepAdmitting` |
| (12) | Maintenance → pgstore | the epoch, one rebuilt row per spec, attempts of each job for the GC plan | `internal/pgstore/pgstore.go:Store.EnsureEpoch`, `internal/pgstore/rebuild.go:Store.RebuildJob`, `internal/pgstore/pgstore.go:Store.JobAttempts` |
| (13) | Maintenance → objstore | lists and reads `jobs/`, `images/` and `blobs/`; writes the epoch record; deletes through `control.Deleter` (the S3 adapter itself) in `gc --delete` only | `internal/control/maintenance.go:Service.listAll`, `internal/control/maintenance.go:Deleter`, `internal/objstore/s3.go:S3.Delete` |
| (14) | pgstore → Postgres | SQL over a `pgx` pool | `internal/pgstore/pgstore.go:Open`, `internal/pgstore/db/queries.sql.go` |
| (15) | objstore → Object store | the S3 API with the keys | `internal/objstore/s3.go:NewS3` |
