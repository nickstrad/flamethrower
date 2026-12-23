# Build slices 2–7 — Opus 5.5 (with Opus and Sonnet helpers) — 2026-12-23

Branch / commits: `opus/build`, 6723a49 … 5568068 (slice 2: 6723a49, 13ea891, 8538f54
merge of helper/control-props, d04abe7; slices 3–4: 10b17fb and the CLI-resend commit; slice 5:
d24dec8; slice 6: 9dd9dbc, 444dbb4, merge of helper/s6-telemetry; slice 7: f5930e6,
5568068; cache properties: merge of helper/cache-props). `git log main..opus/build` is the
full list.

## What was done

- Slice 2: `cmd/flamed` (serve/migrate) and `cmd/flame-agent`; the agent now registers the
  `firecracker` capability (it did not, so nothing was ever granted) and a NULL capability
  list no longer hides every job. `flame debug audit`/`bucket-ls` (the oracle).
  `demo-s2` PASS. Helper (Opus): I4/I11/I12 concurrent families on real Postgres, memory
  and SeaweedFS — no product bugs; mutation checks caught. Helper (Sonnet): blob-cache
  state machine — four cache bugs fixed (reopen over cap, oversized object not
  `blob_corrupt`, one waiter's cancel failing others, waiter ignoring its deadline).
- Slice 3: `internal/crashpoint`, `FLAME_ADMIT_TIMEOUT`; `demo-s3` PASS with every crash
  point, an agent SIGKILL mid-run (VMM died with it) and a 10 s SeaweedFS outage. Found:
  executions undercounted for failures before the first heartbeat (fixed in
  `SettleFailure`); submits lost right after the store restart (the CLI now resends on
  infrastructure errors — submit is idempotent by job ID).
- Slice 4: `demo-s4` (churn) PASS: kill during LEASED, crash mid-upload, join, drain,
  SIGSTOP past TTL then rejoin, stale state-dir copy refused (exit 3, no loop), three
  cancels, `--allow-no-vm` node granted nothing.
- Slice 5: aarch64 image built with no ARM execution; agent config via environment,
  `--cgroup-root self`, `deploy/systemd/`; `demo-s5` cross-build PASS, emulated and native
  ARM legs PENDING, x86 cluster legs PASS under a transient `Delegate=yes` unit.
- Slice 6: live log segments (2 s flush, upload off the console path), `GET …/logs?after=N`,
  `flame job logs -f`; LogSpool property (mutation: dropping the cap clamp caught); the SDK
  launcher no longer mixes Firecracker's own log into the guest console. Helper (Sonnet):
  snapshots, `/v1/status`, `flame top`, OTel+Prometheus `/metrics`, `job_events`
  retention. `demo-s6` PASS (median follow delay ~1.5 s).
- Slice 7: `flamed rebuild`, `flamed gc [--delete]` under a schema-scoped advisory lock,
  `GET /v1/gc` + `flame gc`, `audit --blobs`; I10/I14 property (mutation: GC deleting
  winners caught); found and fixed: closing the session did not release the lock at once.
  `demo-s7` PASS.
- Plan changes: PLAN.md section 5 Telemetry row names the exporter (helper); section 2.5
  gains `/v1/status`; section 3.2 `job_events` row gains the retention rule. No invariant
  changed.
- Not done: slice 3–5 stateful model properties are with a helper (merged separately if
  they pass); slice 8.

## Pain points

- `agent_work/pain-points/resolved/2026-12-23-seaweedfs-restart-not-ready.md` (new): compose
  `--wait` returns before SeaweedFS answers.
- `agent_work/pain-points/2026-12-23-subagent-worktrees-cut-from-main.md` (existing) bit
  every helper again; each brief now starts with `git checkout -B … origin/opus/build`.

## Scripts

- Added `scripts/lib-demo.sh` and `scripts/demo-s2.sh` … `demo-s7.sh` (product harnesses,
  indexed in README.md's demo table, not in agent_work/scripts).
- `agent_work/scripts/check-imports.sh` extended by the telemetry helper (otel/prometheus
  only in `internal/telemetry` and `cmd/`); gate.sh reused unchanged.

## Knowledge

- `docs/knowledge/operating-flamethrower.md` (new): configuration, crash points, lock,
  rebuild, extra routes, CLI retry, audit.
- `agent_work/kb/harness-gotchas.md` (new); `agent_work/kb/control-integration-families.md`
  (helper, new).

## Questions

none — slice 5's ARM legs wait on PLAN.md section 11 q5 (qemu) and the Pis, both already
Nick's.
