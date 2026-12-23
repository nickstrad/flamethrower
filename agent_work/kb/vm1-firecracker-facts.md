# vm-1: what Firecracker has to work with

Fable 5.2, plan, 2026-12-23. Every line was observed on vm-1 on that date.

- KVM works for root on the host: `/dev/kvm` is `crw-rw---- root kvm`, CPU flags include
  `vmx`, `/sys/module/kvm_intel/parameters/nested` is `Y`. vm-1 is itself a KVM guest
  (DigitalOcean droplet), so microVMs here are nested.
- `agent_work/scripts/kvm-smoke.sh` printed `VERDICT: PASS`: Firecracker v1.17.0
  (`/usr/local/bin/firecracker`, `jailer` beside it) booted
  `/var/lib/firecracker/vmlinux.bin` + a copy of `hello-rootfs.ext4` to the Alpine 3.8
  login prompt in under 12 s, started with `--no-api --config-file`.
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
- Not installed: `qemu-system-aarch64` (needed for the slice 1 ARM image check), `sqlc`.
  Installed: Go 1.26.8, Docker, `psql`, `mkfs.ext4`, `duckdb`.
- Ports taken by other projects' containers: 5432 (tsdb Postgres), 8080, 8333, 8888, 9333
  (tsdb SeaweedFS), 18333 (sqlite-internals SeaweedFS).
- `github.com/firecracker-microvm/firecracker-go-sdk`: `go list -m …@latest` gives v1.0.0,
  dated 2022-08-31. The machine kb records an SDK-driven boot against v1.17.0 on
  2026-09-18 from `/root/Software/agent-handler`; that directory no longer exists, so the
  code that proved it cannot be reread. PLAN.md section 6.1 re-proves it in slice 0.
- Pushing: the clone's `origin` must be the SSH URL (`git@github.com:nickstrad/flamethrower.git`).
  The HTTPS URL fails non-interactively with "could not read Username"; `gh` on this
  machine is set up for SSH (Fable 5.2, 2026-12-23).
