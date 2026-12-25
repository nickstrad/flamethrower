# The commit rule, through flamed's components

A dynamic diagram: one successful attempt's `Complete`, numbered in order, across the
components of [flamed-components.md](flamed-components.md). It shows the rule of PLAN.md
section 2.3 as the code carries it: intent in Postgres, commit in the bucket, confirm in
Postgres. Notation and upkeep: [README.md](README.md).

Checked against the code at `14582dd` (2026-12-25).

## Diagram

The Mermaid source is [diagrams/commit-rule.mmd](diagrams/commit-rule.mmd); the text
below is rendered from it by the `draw-visual` skill and is never edited by hand.

```mermaid
%% draw-visual:
sequenceDiagram
  participant AG as flame-agent
  participant OS as Object store
  participant API as HTTP API
  participant UC as Use cases
  participant PG as pgstore
  AG->>OS: (1) PUT output.tar, logs
  AG->>OS: (2) PUT outcome.json last
  AG->>API: (3) POST complete
  API->>UC: (4) Complete
  UC->>PG: (5) GetAttempt
  UC->>OS: (6) GET outcome.json
  UC->>OS: (7) GET output.tar, hash it
  UC->>PG: (8) DecideIntent
  Note over PG: job FINALIZING, decision stored
  UC->>OS: (9) create result.json
  Note over OS: the commit
  UC->>PG: (10) ConfirmTerminal
  UC-->>API: (11) published result
  API-->>AG: (12) 200 recorded
  Note over AG,PG: a crash after (8) leaves FINALIZING, the reaper republishes it
```

<!-- draw-visual: diagrams/commit-rule.mmd -->
```text
┌─────────────┐     ┌──────────────┐     ┌──────────┐     ┌───────────┐     ┌─────────┐
│ flame-agent │     │ Object store │     │ HTTP API │     │ Use cases │     │ pgstore │
└──────┬──────┘     └───────┬──────┘     └─────┬────┘     └─────┬─────┘     └────┬────┘
       │                    │                  │                │                │
       │ (1) PUT output.tar, logs              │                │                │
       ├───────────────────►│                  │                │                │
       │                    │                  │                │                │
       │ (2) PUT outcome.json last             │                │                │
       ├───────────────────►│                  │                │                │
       │                    │                  │                │                │
       │ (3) POST complete  │                  │                │                │
       ├──────────────────────────────────────►│                │                │
       │                    │                  │                │                │
       │                    │                  │ (4) Complete   │                │
       │                    │                  ├───────────────►│                │
       │                    │                  │                │                │
       │                    │                  │                │ (5) GetAttempt │
       │                    │                  │                ├───────────────►│
       │                    │                  │                │                │
       │                    │ (6) GET outcome.json              │                │
       │                    │◄──────────────────────────────────┤                │
       │                    │                  │                │                │
       │                    │ (7) GET output.tar, hash it       │                │
       │                    │◄──────────────────────────────────┤                │
       │                    │                  │                │                │
       │                    │                  │                │ (8) DecideIntent
       │                    │                  │                ├───────────────►│
       │                    │                  │                │                │
       │                    │                  │                ┌─────────────────────────────────┐
       │                    │                  │                │ job FINALIZING, decision stored │
       │                    │                  │                └─────────────────────────────────┘
       │                    │                  │                │                │
       │                    │ (9) create result.json            │                │
       │                    │◄──────────────────────────────────┤                │
       │                    │                  │                │                │
       │              ┌────────────┐           │                │                │
       │              │ the commit │           │                │                │
       │              └────────────┘           │                │                │
       │                    │                  │                │                │
       │                    │                  │                │ (10) ConfirmTerminal
       │                    │                  │                ├───────────────►│
       │                    │                  │                │                │
       │                    │                  │ (11) published result           │
       │                    │                  │◄┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┤                │
       │                    │                  │                │                │
       │ (12) 200 recorded  │                  │                │                │
       │◄┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┈┤                │                │
       │                    │                  │                │                │
      ┌───────────────────────────────────────────────────────────────────────────┐
      │      a crash after (8) leaves FINALIZING, the reaper republishes it       │
      └───────────────────────────────────────────────────────────────────────────┘
       │                    │                  │                │                │
```

## Boxes

| Box | What it stands for | In the code |
|---|---|---|
| **flame-agent** | The attempt worker of the agent that ran the attempt ([agent-components.md](agent-components.md)) | `internal/agent/node.go:Node.runGrant` |
| **Object store** | The bucket, through signed URLs for the agent and the S3 API for `flamed` | `internal/objstore/s3.go:S3` |
| **HTTP API** | `flamed`'s `/v1` handlers | `internal/httpapi/server.go:Server.complete` |
| **Use cases** | `control.Service` | `internal/control/service.go:Service.Complete` |
| **pgstore** | `control.Store` over Postgres | `internal/pgstore/membership.go:Store.DecideIntent` |

## Arrows

| Arrow | From → to | What it carries | Carried by |
|---|---|---|---|
| (1) | flame-agent → Object store | signed create-if-absent PUTs of `output.tar` and the log segments under the attempt's prefix; a 412 is followed by a signed HEAD (same size: done; different: `artifact_conflict`) | `internal/agent/node.go:Node.upload`, `internal/httpapi/transfer.go:Transfer.Put`, `internal/httpapi/transfer.go:Transfer.Head` |
| (2) | flame-agent → Object store | `outcome.json`, written last: its presence means the attempt's files are all there | `internal/agent/node.go:Node.upload` |
| (3) | flame-agent → HTTP API | `POST /v1/attempts/{attempt_id}/complete`, repeated until a definite answer | `POST /v1/attempts/{attempt_id}/complete`, `internal/httpapi/client.go:Client.Complete` |
| (4) | HTTP API → Use cases | `Service.Complete(attempt_id)`, idempotent by attempt ID | `internal/httpapi/server.go:Server.complete` |
| (5) | Use cases → pgstore | the attempt row; an unknown attempt is `409 unknown_attempt` | `internal/pgstore/pgstore.go:Store.GetAttempt` |
| (6) | Use cases → Object store | reads `outcome.json`; missing or invalid is `400 no_outcome` | `internal/control/service.go:Service.readOutcome` |
| (7) | Use cases → Object store | on a success outcome, streams `output.tar` and checks its length and SHA-256 against the outcome. A failed outcome goes to `SettleFailure` instead, and to a failure decision if the budget is spent | `internal/control/service.go:Service.verifyOutput`, `internal/pgstore/membership.go:Store.SettleFailure` |
| (8) | Use cases → pgstore | the intent: the decision bytes are stored on the job row, which moves to FINALIZING, and every other live attempt is asked to stop; refused if the job is already decided | `internal/control/service.go:Service.Decide`, `internal/pgstore/membership.go:Store.DecideIntent` |
| (9) | Use cases → Object store | the commit: `result.json` written create-if-absent. If one is already there with other bytes, the bucket wins and the row's decision is replaced | `internal/control/service.go:Service.publish`, `internal/objstore/s3.go:S3.CreateIfAbsent` |
| (10) | Use cases → pgstore | the confirmation: the job row takes the terminal state | `internal/pgstore/membership.go:Store.ConfirmTerminal` |
| (11) | Use cases → HTTP API | the published result, which may not be the one proposed | `internal/control/service.go:CompleteAnswer` |
| (12) | HTTP API → flame-agent | `200` with `recorded` and the result | `internal/httpapi/server.go:Server.complete` |

A crash between (8) and (10) leaves the job FINALIZING with its decision stored; the
reaper's next tick, or the next `flamed` start, publishes it again from (9)
(`internal/control/service.go:Service.finishFinalizing`). The crash points
`decide.after_intent` and `decide.after_result` sit just after (8) and (9). Submit follows
the same three steps: `AdmitIntent`, `spec.json` created if absent, `ConfirmAdmitted`
(`internal/control/service.go:Service.Submit`).
