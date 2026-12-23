# docs/knowledge — durable project knowledge

Contracts a caller may rely on, and verified facts the project depends on. Each note states
what was verified, how, when and by whom. Working notes and gotchas belong in
`agent_work/kb/`.

## Index

- [launcher-qualification.md](launcher-qualification.md) — PLAN 6.1 table on vm-1; SDK is the
  default launcher, config-file the fallback; the SDK start-context gotcha.
- [seaweedfs-s3-behaviour.md](seaweedfs-s3-behaviour.md) — 412 on conflict, signed conditional
  PUTs, slow losers, list order, durability.
- [guest-contract.md](guest-contract.md) — what flame-init gives a job: drives, `/work`, exit
  codes, deterministic output tars.
- [operating-flamethrower.md](operating-flamethrower.md) — flamed/flame-agent configuration,
  crash points, the maintenance lock, rebuild, extra routes, CLI retry and the audit oracle.
- [arm64-legs.md](arm64-legs.md) — the Pis are Pi 3 boards and cannot run Firecracker (no
  GIC); the QEMU profile that boots the pinned arm64 guest on vm-1, and why its console is a
  PCI serial port.
- [jailer.md](jailer.md) — the opt-in jailer (slice 8): chroot layout, uid 64000, seccomp,
  cgroup unchanged, the watchdog that replaces Pdeathsig, the slot holder.
- [adversarial-sol.md](adversarial-sol.md) — Sol's x86 boundary/recovery evidence, the left-down cleanup oracle conflict, raw-console cap fixtures and private reserve thresholds.
