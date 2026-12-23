# Nick's rulings on PLAN.md section 11 — Fable 5.2 (planner) — 2026-12-23

Branch / commits: `fable/rulings`, fast-forwarded into `opus/build` (one commit, this one).

## What was done

- Recorded Nick's rulings (2026-12-22) in PLAN.md section 11: question 10 settled (no host
  execution, ever), question 4's power-pull settled (not for now), question 5 left to Fable.
- **Plan changes, all in PLAN.md in this commit.** New decision D24: no simulation is added
  for power loss, although Nick allowed it; the reasoning is in section 7, "Power loss".
  New decision D25: `qemu-system-aarch64` is installed on vm-1. New invariant **I15** (a
  node trusts nothing on its disk after a restart). New **slice 9**, after slice 8; no
  earlier slice changes content or order. Section 9's emulated profile is corrected (PCI
  serial console, not PL011). Sections 0, 6.1, 6.2 and 9 now carry the Pi 3 fact and the
  lab-tools review result.
- Installed `qemu-system-arm` (79 MB) and booted the pinned arm64 guest with it:
  `agent_work/scripts/qemu-arm64-probe.sh` prints `VERDICT: PASS`.
- Found by reading, not yet reproduced: the blob cache (`internal/agent/cache.go`) treats
  any file named by a digest as a ready entry after a restart, and writes entries without
  syncing. Recorded as the first "Built" item of slice 9 and in STATE.md for the review of
  `opus/build`. No product code was changed in this pass.
- Reviewed lab-tools `feat/firecracker-host-setup` and did not merge it; findings are in
  `/root/runs/flamethrower-2026-12-22/fable-rulings-report.md`.
- README.md and STATE.md updated. `agent_work/scripts/check-agent-work.sh opus/build`: OK.
- **`agent_work/scripts/gate.sh opus/build`: `GATE: FAIL`**, at `make test-int`, on
  `TestRebuildAndGCProperty_I10_I14`. Every other step passed. This change touches no Go
  code; the failure is a rapid case that exists on `opus/build` and reproduces from its
  seed. Filed as a question (below) rather than fixed, since this pass changes no product
  or test code.

## Pain points

`agent_work/pain-points/resolved/2026-12-23-qemu-arm64-silent-console.md` — added and
resolved in this pass.

## Scripts

Added `agent_work/scripts/qemu-arm64-probe.sh` with its index line in
`agent_work/scripts/README.md`. Reused `agent_work/scripts/check-agent-work.sh`.

## Knowledge

Added `docs/knowledge/arm64-legs.md` (indexed in `docs/knowledge/README.md`). Updated
`agent_work/kb/vm1-firecracker-facts.md` (qemu installed, console and NIC notes). The
machine store has the qemu install as an environment fact.

## Questions

Added `agent_work/questions/answered/2026-12-23-rebuild-property-fails-on-four-cancels.md`.
`agent_work/questions/2026-12-23-release-after-lease-expiry.md` is still open with the
planner; it was outside this pass.
