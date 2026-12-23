# STATE — Flamethrower

**Goal.** A control plane that sends work to a cluster of Firecracker microVMs, with nodes
joining and leaving, object storage as the durable record and Postgres for live and cached
data. Spec and plan: [PLAN.md](PLAN.md). Standards: [CODING-APPROACH.md](CODING-APPROACH.md).
Agent rules: [AGENTS.md](AGENTS.md).

**Status (2026-12-23, Opus build run).** Slices 0 and 1 built on branch `opus/build`,
harnesses `VERDICT: PASS` (`make demo-s0`, `make demo-s1`); not yet reviewed (Fable reviews
Opus builds) or merged to `main`. Slice 2 is next.

## Done

- Plan final (2e4e09f … 30704ed); dispositions in PLAN.md section 12.
- Slice 0: skeleton, compose, Makefile budgets, pins and image recipe, slot locks, cgroups,
  `flame preflight`, gate and import check. Launcher decision: SDK default, config-file
  fallback (`docs/knowledge/launcher-qualification.md`).
- Slice 1: flame-init, guestio, both runners, runner contract suite, `flame run-local`,
  `scripts/demo-s1.sh`. Emulated ARM leg: `PENDING` (no qemu).
- Written ahead, not yet exercised against services: `internal/pgstore`, `internal/control`,
  `internal/httpapi`, `internal/agent` node loop.

## In progress

- Slice 2 (first distributed job): `cmd/flamed`, `cmd/flame-agent`, pgstore/control
  integration tests, `scripts/demo-s2.sh`. Progress rows:
  `/root/runs/flamethrower-2026-12-22/build-progress.md`.

## Next, in order

1. Slice 2, then 3 and 4 on `opus/build`.
2. Fable review of `opus/build`; merge to `main` only on PASS.
3. Slices 5 and 6 (slice 5's Pi leg stays `PENDING` while the Pis are down).

## Open decisions and blockers

- Nick: the ten questions in PLAN.md section 11. The ones that could change the design are
  1 (is "work" batch jobs?) and 2 (do guests need network?). Question 5 (install
  `qemu-system-aarch64` on vm-1) gates the emulated ARM leg of slice 1; without it that
  leg reports `PENDING`.
- Nick: the Pi cluster (pi-01..pi-04) is offline. The native ARM result stays `PENDING`
  until one Pi passes the runbook in PLAN.md section 9. Kernel changes and power-pull
  tests on a Pi need his word.
- Fable (reviewer): lab-tools branch `feat/firecracker-host-setup` (33d9482, a5734db) has
  not had its review. Flamethrower uses its install at `/opt/lab-firecracker` read-only by
  path and digest; if the review fails it, slice 0 installs the same pinned release.

## Resume

- Work on a branch per unit of work in a worktree; `main` holds only landed work.
- Build branch `opus/build` in `/root/Software/flamethrower`. The build run is
  `/root/runs/flamethrower-2026-12-22/run-opus-build.sh`; it writes `opus.done` when it ends. Run records for the planning round
  are under `/root/runs/flamethrower-2026-12-22/` (`fablefinal.done` marks this revision).
- To check the host is still able to run VMs: `agent_work/scripts/kvm-smoke.sh`.
