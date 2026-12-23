# Slice 8 (partial): admission control, HTTP fault harness, demo-s8 — Opus 5.5 — 2026-12-23

Branch: `opus/build`. The jailer half of slice 8 is a separate helper branch
(`helper/jailer`) with its own work log.

## What was done

- `internal/httpapi/admit.go`: `Admission` (concurrency bound + integer token bucket with an
  injected clock), `limit()` wrapper answering 429 `overload` with `Retry-After` before the
  handler; per-route: client routes share `MaxClient`, submit also takes `MaxSubmits` and
  the rate bucket; agent routes are not limited. `NewHTTPServer` + `DefaultTimeouts`.
- flamed reads `FLAME_MAX_SUBMITS`, `FLAME_MAX_CLIENT`, `FLAME_SUBMIT_RATE`,
  `FLAME_SUBMIT_BURST`.
- Properties: `TestAdmissionNeverPastBound` (state machine vs an exact integer model:
  never past the concurrency bound, any window within burst + rate·span, no refusal below
  both bounds) and `TestAdmissionConcurrentHTTP` (real concurrent HTTP held at a barrier).
  Mutations caught: `>=` → `>` on the concurrency check (both fail); half-token debit
  (model check fails). Fault tests: slow headers, hung body, RST mid-body; mutation
  (timeouts removed) caught.
- `scripts/demo-s8.sh` / `make demo-s8`: VERDICT PASS (disk reserve, memory and fork
  bombs, 400-submit flood: 76 accepted ≤ bound 79, 324 × 429 p99 32 ms, no row or spec for
  any refusal, long jobs SUCCEEDED, agents never fenced, audit PASS).
- After merging `helper/jailer`, `demo-s8` runs every agent jailed and checks a live VMM's
  credentials (uid 64000 ×4, CapEff 0, NoNewPrivs 1, Seccomp 2, own mount namespace):
  VERDICT PASS. Removed a stray darwin `flame-agent` binary tracked at the repo root
  since 6723a49 (found by the jailer helper) and ignored root-level binaries.
- demo-s7's late-Complete check sampled only RUNNING attempts and found none under CPU
  contention; it now takes any old-epoch attempt (all are unknown after the rebuild).
- No plan change: slice 8's bound and 429 shape are as PLAN.md 2.5 and section 8 state.

## Pain points

`agent_work/pain-points/2026-12-23-edited-running-demo-script.md` and `agent_work/pain-points/2026-12-23-go-cache-cleaned-mid-gate.md` (new). Otherwise none new as files — the three surprises (agent drain on TERM holding the harness, cache
size, submit validation) are harness knowledge, written in `agent_work/kb/harness-gotchas.md`.

## Scripts

Added `scripts/demo-s8.sh` (product harness, in README's demo table); reused
`scripts/lib-demo.sh` unchanged.

## Knowledge

Updated `docs/knowledge/operating-flamethrower.md` (admission env, timeouts, CLI retry on
429) and `agent_work/kb/harness-gotchas.md` (demo-s8 section).

## Questions

none — the jailer outcome is reported by its helper.
