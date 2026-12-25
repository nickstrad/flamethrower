# Operator paths that bypass flamed

[containers.md](containers.md) says only `flamed` holds the store credentials. That is true
of every process in normal operation, and of every path a submitter takes. Four operator
commands in the `flame` binary step outside it: they are configured with `flamed`'s own
Postgres URL and object-store keys, or they boot a VM on the host they run on. Harnesses
use them as oracles (`flame debug audit` reads the stores "directly, never through
flamed"), and an operator uses them to check a host before an agent runs there. They are
drawn apart so the main picture stays the one a reader can rely on. Notation and upkeep:
[README.md](README.md).

Checked against the code at `14582dd` (2026-12-25).

## Diagram

```mermaid
flowchart LR
  operator["<b>Operator</b><br/>[Person]"]
  flame["<b>flame</b><br/>[Container: Go CLI]<br/>preflight, debug audit,<br/>debug bucket-ls/cat, run-local"]
  pg[("<b>Postgres</b><br/>[Container]")]
  s3[("<b>Object store</b><br/>[Container]")]
  vm["<b>microVM</b><br/>[Container, on this host]<br/>no flamed, no agent"]

  operator -->|"(1)"| flame
  flame -->|"(2) SQL"| pg
  flame -->|"(3) S3 API, keys"| s3
  flame -->|"(4) exec, own cgroup root"| vm

  classDef person fill:#08427b,stroke:#052e56,color:#fff
  classDef container fill:#1168bd,stroke:#0b4884,color:#fff
  classDef store fill:#438dd5,stroke:#2e6295,color:#fff
  class operator person
  class flame,vm container
  class pg,s3 store
```

<!-- c4-text: diagrams/operator-paths.py -->
```text
┌────────────────────────────────┐                    ┌────────────────────────────┐
│ Operator                       │           (2) SQL  │ Postgres                   │
│ [Person]                       │         ┌─────────▶│ [Container]                │
└───────────┬────────────────────┘         │          └────────────────────────────┘
            │                              │
            │(1)                           │
            ▼                              │
┌────────────────────────────────┐         │          ┌────────────────────────────┐
│ flame                          ├─────────┘          │ Object store               │
│ [Container: Go CLI]            ├───────────────────▶│ [Container]                │
│ preflight, debug audit,        │  (3) S3 API, keys  └────────────────────────────┘
│ debug bucket-ls/cat, run-local │
└──────────────┬─────────────────┘
               │
               │
               │                                      ┌────────────────────────────┐
               │ (4) exec, own cgroup root            │ microVM                    │
               └─────────────────────────────────────▶│ [Container, on this host]  │
                                                      │ no flamed, no agent        │
                                                      └────────────────────────────┘
```

## Boxes

| Box | What it stands for | In the code |
|---|---|---|
| **Operator** | Whoever holds `flamed`'s secrets on the host they run the command on | `internal/secret/secret.go:Get` |
| **flame** | The same CLI binary as in [containers.md](containers.md), in its operator commands | `internal/cli/local_linux.go:preflightCmd`, `internal/cli/local_linux.go:runLocalCmd`, `internal/cli/debug.go:debugCmd` |
| **Postgres** | The same database `flamed` uses | `compose.yaml:postgres` |
| **Object store** | The same bucket `flamed` uses | `compose.yaml:seaweedfs` |
| **microVM** | A VM booted on the local host by the same runners the agent uses, in a cgroup root of the command's own (`preflight-<pid>` for preflight) | `internal/vmm/firecracker/sdk_linux.go:SDKRunner`, `internal/vmm/firecracker/config_linux.go:Runner` |

## Arrows

| Arrow | From → to | Protocol, direction | Carried by |
|---|---|---|---|
| (1) | Operator → flame | runs `flame preflight` (its service rows run when `FLAME_PG_URL` and the `FLAME_S3_*` keys are set; `--no-services` skips them), `flame debug audit`, `flame debug bucket-ls`, `flame debug bucket-cat`, `flame run-local` | `internal/cli/local_linux.go:preflightCmd`, `internal/cli/audit.go:auditCmd`, `internal/cli/audit.go:bucketLsCmd`, `internal/cli/audit.go:bucketCatCmd`, `internal/cli/local_linux.go:runLocalCmd` |
| (2) | flame → Postgres | SQL over `pgx` with `FLAME_PG_URL`: preflight pings; the audit reads every job and attempt row; the CLI dials | `internal/preflight/services.go:Services`, `internal/cli/audit.go:openAudit` |
| (3) | flame → Object store | the S3 API with `FLAME_S3_ACCESS_KEY` and `FLAME_S3_SECRET_KEY`: preflight writes and deletes probe objects under `preflight/<id>` and tests a signed conditional PUT; the audit and `bucket-ls`/`bucket-cat` list and read; the CLI dials | `internal/preflight/services.go:Services`, `internal/cli/audit.go:openAudit` |
| (4) | flame → microVM | `run-local` boots one VM for one command, and so does `image build --verify` (N4); `preflight` boots several to qualify each launcher (PLAN.md section 6.1). Same runners, slot locks and cgroup kill as the agent | `internal/cli/local_linux.go:runLocalCmd`, `internal/cli/local_linux.go:verifyBoot`, `internal/preflight/host_linux.go:qualify`, `internal/agent/attempt.go:RunAttempt` |

`flame preflight --remote` is not drawn here: it checks the node's view through `flamed`
(`GET /v1/healthz`, then a signed PUT and GET), which is arrows (4) and (5) of
[containers.md](containers.md).
