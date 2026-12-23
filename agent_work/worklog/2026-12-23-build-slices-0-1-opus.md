# Build slices 0 and 1 — Opus 5.5 — 2026-12-23

Branch / commits: `opus/build` (slice 0–1 commits on top of d916256; see git log)

## What was done

- Slice 0: module skeleton, `compose.yaml` (Postgres 25432, SeaweedFS 28333), Makefile with
  the four test budgets, `images/pins.env` + `images/build-images.sh`, VM slot locks,
  per-attempt cgroups, `flame preflight [--json] [--remote]`, cross-builds, `gate.sh`,
  `check-imports.sh`. Harness `scripts/demo-s0.sh`: VERDICT PASS (every row PASS, 16.5 s).
- Launcher decision (PLAN.md 6.1): both launchers pass every row; SDK v1.0.0 is the
  default (`docs/knowledge/launcher-qualification.md`).
- Slice 1: `flame-init`, `internal/guestio` (helper agent), `vmm.Runner` (SDK and
  config-file) + scripted runner, runner contract suite (10 cases, PASS on both launchers
  with `FLAME_TEST_KVM=1`), `flame run-local`. Harness `scripts/demo-s1.sh`: VERDICT PASS
  (9 classification cases + kill_launcher). `scripts/demo-s1-arm64.sh` reports
  `PENDING (emulated-arm64)`: qemu-system-aarch64 is not installed (PLAN.md 11 q5).
- Also present but not yet exercised against real services: `internal/pgstore`,
  `internal/control`, `internal/httpapi`, `internal/agent` node loop (slice 2 wires them).
- Mutation checks: flipping `exitCode != 0` to `> 0` in `domain.Classify` is caught by the
  totality property (negative exit drawn); guestio and objstore helpers ran their own
  mutation checks (digest check removed, attempt check removed, conditional header dropped)
  and each was caught by the property or contract suite.
- **Plan change:** PLAN.md section 5, rapid row — test-helper packages named `*test`
  (`runnertest`, `objstoretest`) may import rapid; `check-imports.sh` enforces it.

## Pain points

- `agent_work/pain-points/2026-12-23-firecracker-serial-is-slow.md` (new): ~21 KB/s console.
- `agent_work/pain-points/2026-12-23-subagent-worktrees-cut-from-main.md` (new): helper
  worktrees were cut from `main`, not the build branch.
- SDK start-context bug (30 s ctx killed the VMM) is recorded as a knowledge note rather
  than a pain point, since it is fixed: `docs/knowledge/launcher-qualification.md`.

## Scripts

- `agent_work/scripts/gate.sh` and `agent_work/scripts/check-imports.sh` added and indexed.
- `agent_work/scripts/README.md` index updated: `kvm-smoke.sh` superseded by preflight for
  the v1.19.0 pair. Product demo drivers: `scripts/demo-s0.sh`, `scripts/demo-s1.sh`,
  `scripts/demo-s1-arm64.sh`.

## Knowledge

- `docs/knowledge/launcher-qualification.md`, `docs/knowledge/seaweedfs-s3-behaviour.md`,
  `docs/knowledge/guest-contract.md` added and indexed in `docs/knowledge/README.md`.

## Questions

none — the only open item (qemu for the emulated ARM leg) is already Nick's PLAN.md 11 q5.
