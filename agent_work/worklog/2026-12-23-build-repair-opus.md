# Build repair round (Fable review findings 1–7 and minors) — Opus 5.5 — 2026-12-23

Branch / commits: `opus/build`, 2d1f6e6 … (see `git log e8d35f8..opus/build`); report:
`/root/runs/flamethrower-2026-12-22/build-repair-report.md`.

## What was done

- F1: `verifyOutput` separates a wrong/missing output from a read fault; the loss path
  leaves the attempt unsettled on a fault, `Complete` answers it retryable. Two regression
  tests with `objstore.Faulty`, both fail on the old code.
- F2: the I10/I14 driver stops cancelled attempts; seed 9700381385910583831 is a named
  test, a gate step (`make test-seeds`) and a committed rapid failure file.
- F3: `flame node drain` finishes on the agent (heartbeat `drain_ms`, the SIGTERM path);
  `drain_test.go`; demo-s4 waits for the drained node to exit 0 and reach `LEFT`.
- F4: `pgstore.Lock.Check/Watch`; `flamed serve` exits non-zero on a lost lock,
  `gc --delete` re-checks before deleting; Go test with `pg_terminate_backend`; demo-s7 leg.
- F5: the gate fails on skips outside `gate-skip-allowlist.txt` and runs
  `make test-s3-restart`; SeaweedFS has a health check.
- F6: `flame preflight --remote` writes fresh random bytes and reads them back through a
  signed GET (`POST /v1/blobs/uploads` returns one for stored digests); `probe_test.go`.
- F7: `demo_cleanup` deletes its prefix and schema; `scripts/clean-demo-store.sh`.
- Minors: see the report's table (fixed or deferred with a reason each).
- Every demo rerun on the store emptied by the new script: s0, s1, s2, s3, s4, s6, s7, s8
  `PASS`; s1-arm64 and s5 `PENDING` as before.

## Pain points

- `agent_work/pain-points/2026-12-23-demos-fill-the-object-store.md` (new; the full
  store Fable hit, now fixed and documented).
- `agent_work/pain-points/resolved/2026-12-23-seaweedfs-restart-not-ready.md` (resolved by
  the compose health check).
- `agent_work/pain-points/2026-12-23-go-test-flag-order-rapid-seed.md` (new; a gate run lost
  to flag order in `make test-seeds`).
- The other surprise (demo-s4's identity
  copy now stopped by the new cgroup lock before it logs) is a consequence of a fix and is
  recorded in `agent_work/kb/harness-gotchas.md`.

## Scripts

- Added `scripts/clean-demo-store.sh` (indexed in `agent_work/scripts/README.md`) and
  `agent_work/scripts/gate-skip-allowlist.txt` (indexed).
- Changed `agent_work/scripts/gate.sh` (skip policy, `test-seeds`, `test-s3-restart`) and
  its index line; `Makefile` targets `test-seeds`, `test-s3-restart`, `TESTFLAGS`.

## Knowledge

- `docs/knowledge/operating-flamethrower.md`: serve-lock loss, healthz, drain from the
  control plane, self-fence watchdog, cgroup-root lock (exit 3), disk reserve default,
  the blob `get` URL.
- `docs/knowledge/seaweedfs-s3-behaviour.md`: the restart fact now cites its run.
- `agent_work/kb/harness-gotchas.md`: repair-round section (cleanup, volumes, drain, lock
  backend).

## Questions

- Answered and moved: `agent_work/questions/answered/2026-12-23-rebuild-property-fails-on-four-cancels.md`.
- None new. Deferred minors are listed with reasons in the report rather than filed: none
  needs an owner decision except those touching the plan's settled tables (reason codes,
  error kinds), which the report names for the planner.
