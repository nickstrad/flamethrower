# agent_work/kb — working knowledge about this codebase

Notes for the next agent: how the parts fit, gotchas, tool quirks, why something is the way
it is. One topic per file; index it below with a one-line hook. Every claim cites evidence
(path, symbol, command and output, or commit). Durable contracts and verified environment
facts go in `docs/knowledge/` instead; if the two disagree, `docs/knowledge/` and the code
win.

## Index

- [vm1-firecracker-facts.md](vm1-firecracker-facts.md) — what is installed on vm-1, what
  was verified to boot, and what is too old to build on.
- [control-integration-families.md](control-integration-families.md) — how the control
  plane's Postgres/SeaweedFS integration tests and concurrent families are built, their
  cost, and the model gotchas (non-atomic Complete, lost result replies).
- [harness-gotchas.md](harness-gotchas.md) — writing `scripts/demo-sN.sh`: the shared
  library, charging on agent crashes, store readiness, guest timestamps.
- [jailer-gotchas.md](jailer-gotchas.md) — Firecracker's jailer: Pdeathsig cleared by the
  uid drop, inherited fds closed, cgroup flags to avoid, socket path length, SDK validation.
- [control-model-properties.md](control-model-properties.md) — the stateful model property
  and the membership families: what they read, the second-Service trick for distinct
  clocks, caseBudget, and where SKIP LOCKED changes what "some order explains" means.
- [sol237-fixtures.md](sol237-fixtures.md) — reassigned campaign fixture pitfalls, replay identity and owned restart isolation.
