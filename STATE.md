# STATE — Flamethrower

**Goal.** A control plane that sends work to a cluster of Firecracker microVMs, with nodes
joining and leaving, object storage as the durable record and Postgres for live and cached
data. Spec and plan: [PLAN.md](PLAN.md). Standards: [CODING-APPROACH.md](CODING-APPROACH.md).
Agent rules: [AGENTS.md](AGENTS.md).

**Status (2026-12-23).** Plan final. Fable wrote v1, Astra critiqued it, Fable revised it
with last say (Nick's ruling). No product code exists. Next is slice 0.

## Done

- Plan v1, coding approach, agent files and `agent_work/` scaffolding (2e4e09f, 2dee03d,
  0ddbe54, b44632d).
- Astra's critique: 7 blocking, 13 should-fix, 3 nits. All 23 accepted, six of them by a
  different mechanism than the one proposed. Dispositions: PLAN.md section 12; reasons:
  `/root/runs/flamethrower-2026-12-22/plan-final-response.md`. The commit is the one
  titled `plan: revise to final after Astra's critique`.
- vm-1 reality check: KVM usable. Firecracker v1.17.0 boots (`agent_work/scripts/kvm-smoke.sh`,
  `VERDICT: PASS`); Firecracker v1.19.0 with guest kernel 6.1.155 boots and exits cleanly
  (lab-tools smoke test, `/opt/lab-firecracker`). The plan builds on the v1.19.0 pair.

## In progress

- Nothing.

## Next, in order

1. Slice 0 (ground truth and skeleton, PLAN.md section 8): one fresh builder agent in its
   own worktree. It can start now; nothing in it waits on Nick.
2. Slices 1 to 4 in order, one fresh agent each, each reviewed before landing.
3. Slices 5 and 6 in parallel after 4; then 7; then 8.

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
- Slice 0 decides Go SDK versus config-file launcher by the qualification in PLAN.md 6.1.

## Resume

- Work on a branch per unit of work in a worktree; `main` holds only landed work.
- No background run belongs to this project right now. Run records for the planning round
  are under `/root/runs/flamethrower-2026-12-22/` (`fablefinal.done` marks this revision).
- To check the host is still able to run VMs: `agent_work/scripts/kvm-smoke.sh`.
