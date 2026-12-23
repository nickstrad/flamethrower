# vm-1: what Firecracker has to work with

Fable 5.2, plan, 2026-12-23. Every line was observed on vm-1 on that date.

- KVM works for root on the host: `/dev/kvm` is `crw-rw---- root kvm`, CPU flags include
  `vmx`, `/sys/module/kvm_intel/parameters/nested` is `Y`. vm-1 is itself a KVM guest
  (DigitalOcean droplet), so microVMs here are nested.
- `agent_work/scripts/kvm-smoke.sh` printed `VERDICT: PASS`: Firecracker v1.17.0
  (`/usr/local/bin/firecracker`, `jailer` beside it) booted
  `/var/lib/firecracker/vmlinux.bin` + a copy of `hello-rootfs.ext4` to the Alpine 3.8
  login prompt in under 12 s, started with `--no-api --config-file`.
- **The install this project builds on** (PLAN.md section 6.1) is a second one:
  `/opt/lab-firecracker/bin/{firecracker,jailer}` → `releases/v1.19.0/`, with
  `/opt/lab-firecracker/images/x86_64/vmlinux-6.1.155` (Firecracker CI kernel). It was put
  there by lab-tools branch `feat/firecracker-host-setup` (33d9482, a5734db), whose smoke
  test reached PID 1 and shut down with Firecracker exit code 0, also with `--no-net`
  (`/root/runs/flamethrower-2026-12-22/labtools-report.md`). Release and kernel SHA-256
  pins for x86_64 and aarch64 are in lab-tools `firecracker/fc-common.sh`. That branch's
  review is still owed; use the install read-only and never modify it. Aarch64 images are
  not on disk (`images/` holds `x86_64` only). (Fable 5.2, plan final, 2026-12-23.)
- cgroup v2 is mounted (`stat -fc %T /sys/fs/cgroup` → `cgroup2fs`), controllers `cpuset
  cpu io memory hugetlb pids rdma misc`, and non-root cgroups have `cgroup.kill`
  (`/sys/fs/cgroup/system.slice/cgroup.kill` exists). The plan's per-attempt cgroups rely
  on this; slice 0's preflight re-checks it from the launching context. (Fable 5.2, plan
  final, 2026-12-23.)
- The shared guest kernel is Linux 4.14.174, built 2021. Firecracker validates guest
  kernels 5.10, 6.1 and 6.18 only (its `docs/kernel-policy.md`, read 2026-12-23). Use the
  shared images for smoke checks only; PLAN.md slice 1 builds a 6.1 kernel.
- The shared images are read-only for every project on the machine. Copy the rootfs before
  booting it.
- Sandboxed agent commands can report `/dev/kvm` as absent while the host has it (machine
  kb entry `firecracker-installation.md`). Run the smoke script from the context that will
  launch VMs.
- Capacity: 4 shared vCPUs, 7 GiB RAM, 27 GiB free disk (84% used). `/dev/net/tun` exists
  (not needed: guests have no network in v1).
- Not installed: `sqlc`. Installed: Go 1.26.8, Docker, `psql`, `mkfs.ext4`, `duckdb`, and
  since 2026-12-23 `qemu-system-aarch64` 8.2.2 (`qemu-system-arm`, no recommended packages,
  so no network ROMs: pass `-nic none`). The pinned arm64 kernel has no PL011 driver; use
  `-device pci-serial` and `console=ttyS0` (`docs/knowledge/arm64-legs.md`,
  `agent_work/scripts/qemu-arm64-probe.sh`).
- Ports taken by other projects' containers: 5432 (tsdb Postgres), 8080, 8333, 8888, 9333
  (tsdb SeaweedFS), 18333 (sqlite-internals SeaweedFS).
- `github.com/firecracker-microvm/firecracker-go-sdk`: `go list -m …@latest` gives v1.0.0,
  dated 2022-08-31. The machine kb records an SDK-driven boot against v1.17.0 on
  2026-09-18 from `/root/Software/agent-handler`; that directory no longer exists, so the
  code that proved it cannot be reread. PLAN.md section 6.1 re-proves it in slice 0.
  Upstream main is not dead: `go list -m -json …@main` on 2026-12-23 gave
  `v1.0.1-0.20261110195418-ef254567cf5d` (commit dated 2026-11-10); that revision is the
  second candidate in the slice 0 launcher qualification.
- Pushing: the clone's `origin` must be the SSH URL (`git@github.com:nickstrad/flamethrower.git`).
  The HTTPS URL fails non-interactively with "could not read Username"; `gh` on this
  machine is set up for SSH (Fable 5.2, 2026-12-23).
