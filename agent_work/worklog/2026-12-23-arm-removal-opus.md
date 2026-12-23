# ARM removal — Opus 5.5 — 2026-12-23

Branch / commits: `opus/arm-removal` from `main` at e9096a8 (commits listed in
`/root/runs/flamethrower-2026-12-22/arm-removal-report.md`).

## What was done

Nick ruled on 2026-12-23 that ARM support goes: the platform is x86_64 only (PLAN.md D26,
recorded with his reasons; D25 withdrawn; section 9 replaced; slice 5 rewritten as
architecture-aware placement and agent packaging).

- Product code: `domain.ArchARM64` removed; job, manifest and register validation accept
  amd64 only (`Register` refuses any other arch; the `nodes.arch` CHECK in migration
  00001 is left as written: a new migration would bump the schema version and force
  `flamed migrate` on every existing database, an x86 behavior change); `flame-agent` refuses to
  start on a non-amd64 host; `flame preflight` adds a FAIL `arch` row on such a host (no
  row on amd64, so the x86 report is unchanged); `flame image push` maps x86_64 only.
- Builds and demos: `make cross` and the gate build linux/amd64 only (the darwin/arm64 CLI
  build went too); the `demo-s1-arm64` target and its script, the emulator probe script and the
  knowledge note on the ARM legs deleted (paths in the report);
  aarch64 pins and the aarch64 path of `images/build-images.sh` and `kvm-smoke.sh` removed.
  `demo-s5` now ends in PASS: a 4-vCPU job on a 2-vCPU node replaces the arm64 pin as the
  `no_eligible_node` case, and `--arch riscv64` replaces the arm64 pin as the refusal.
  `demo-s7`'s orphan-blob submit is refused by `--vcpus 64` instead of an arm64 pin.
- Verification: `agent_work/scripts/gate.sh main` → `GATE: PASS` (coverage 31/31, 15/15,
  15/15) on the second run; the first failed because the arch-narrowing migration bumped
  the schema version, so it was dropped. `run-demos.sh` over demo-s0 … demo-s8 and
  probe-s8 from an emptied demo bucket: all ten `VERDICT: PASS`.

## Model changes

The model properties (PLAN.md section 2.2, 2.3 and 2.4: lifecycles, the commit rule and
membership are unchanged) lost their arm64 nodes and images: `imageArchs` has two
amd64-only tags (`alpine:v1` and an unmoved `stable`), nodes are amd64, and the
"refused arch pin" submit branch is gone because no generated pin can be refused any
more. The no_eligible_node half of I5 is still reached by jobs too large for every node
and nodes without the firecracker capability. `TestLivenessAfterFaults` replaces its
late-joining arm64 node with a late-joining 8-vCPU node and 8-vCPU jobs, so "waits, then
runs" is still exercised. No invariant changed.

## Pain points

none — the removal was mechanical; the only judgment calls (the darwin CLI build, a
migration rather than editing 00001) are recorded in the report, not tooling friction.

## Scripts

Changed: `gate.sh` (linux/amd64 builds only), `run-demos.sh` (no `demo-s1-arm64`),
`kvm-smoke.sh` (no aarch64 branch), `sol-left-down.sh` (non-x86 host is FAIL, not
PENDING); deleted the emulator probe script and its index line in
`agent_work/scripts/README.md`.

## Knowledge

Updated `agent_work/kb/vm1-firecracker-facts.md`, `docs/knowledge/README.md`,
`docs/knowledge/demo-oracles.md` (ARM rows removed, slice 5 rows rewritten, counts
redone), `docs/knowledge/jailer.md`; deleted the knowledge note on the ARM legs and the
resolved pain point about the emulator console. Updated the open pain point
`agent_work/pain-points/2026-12-23-websearch-generic-results.md` so it no longer points
at the removed section.

## Questions

none — the one host-level leftover (the emulator package D25 installed on vm-1) is
noted in the report for Nick; uninstalling it is outside this repository.
