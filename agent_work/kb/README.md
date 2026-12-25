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
  uid drop, inherited fds closed, cgroup flags to avoid, socket path length, SDK validation. Since D36: on by default, cache entries linked, `--jailer=off` for stand-ins.
- [control-model-properties.md](control-model-properties.md) — the stateful model property
  and the membership families: what they read, the second-Service trick for distinct
  clocks, caseBudget, and where SKIP LOCKED changes what "some order explains" means;
  the disrupt action (faults and crashes), coverage as a verdict and the drift guard.
- [agent-property.md](agent-property.md) — the agent's stateful property against the real
  control plane: the manual clock and its scopes, settling in real time, how an in-process
  crash frees the state-directory flock, why seeds reproduce draws but not interleavings.
- [clustertest.md](clustertest.md) — real-process tests (`internal/clustertest`): real
  `flamed`/`flame`/`flame-agent` killed at crash points or by PID, the fake agent, the
  lost-reply proxy, a VM-free real agent, and the facts these tests rely on.
- [install-gotchas.md](install-gotchas.md) — the installers, units and production Compose
  stack: location-free compose configs, the manifest, driving `systemctl --user` from
  root, runtime units, the unit serving an empty database after a loss.
- [diagrams.md](diagrams.md) — building and checking the C4 diagrams in `docs/diagram/`: the
  three places a picture lives, grid-drawing slips, crossings, citations, GitHub rendering.
- [ci-runner-vs-vm1.md](ci-runner-vs-vm1.md) — the GitHub Actions runner against vm-1:
  root, KVM, kernel 7.0, no Firecracker pair; the same tests run; timing differences it
  exposed; how to read a run's logs and probe the runner.
- [cluster-leg.md](cluster-leg.md) — `make demo-cluster` (D40): the two-host layout, the
  nftables dial accounting and link cut, harness gotchas, and the numbers measured between
  vm-1 and nickstradlab.
