# The arm64 legs: what can run, and where

Verified on 2026-12-23 (UTC) by Fable 5.2 on vm-1, except the Pi facts, which Opus 5.5
gathered on the Pis the same day (`/root/runs/flamethrower-2026-12-22/pi-report2.md`).

## The Pi cluster cannot run Firecracker

- pi-01..pi-04 are Raspberry Pi 3 Model B Rev 1.2: BCM2837, Cortex-A53, kernel
  `6.18.65+rpt-rpi-v8`, 4K pages, `/dev/kvm` present and usable by root.
- Firecracker v1.19.0 (aarch64, pinned digest) fails on all four before the guest starts:
  `Error creating the global interrupt controller: Error while calling KVM ioctl for
  setting up the global interrupt controller: No such device (os error 19)`.
- Cause: the SoC's interrupt controllers are Broadcom's, not an ARM GIC. KVM loads but has
  no virtual GIC to offer, and Firecracker on aarch64 always creates an in-kernel GIC. No
  kernel or boot change fixes this.
- The native ARM result needs other hardware: a Pi 4 or 5 (GICv2; outside upstream
  Firecracker testing) or a Graviton or Ampere machine (GICv3). That is Nick's call
  (PLAN.md section 11, question 4).
- No Pi is power-pulled as a test (Nick, 2026-12-22). PLAN.md slice 9 tests that failure
  on vm-1.

## The emulated guest on vm-1

- `qemu-system-aarch64` 8.2.2 is installed (`apt-get install --no-install-recommends
  qemu-system-arm`, 15 packages, 79 MB; PLAN.md D25). The `qemu-kvm.service` that comes
  with it does nothing on this host: its script exits when `/usr/bin/qemu-system-x86_64`
  is absent, and `/sys/kernel/mm/ksm/run` stayed 0.
- The pinned profile (PLAN.md section 9):

  ```sh
  qemu-system-aarch64 -machine virt -cpu cortex-a72 -m 256 -smp 1 \
    -display none -monitor none -no-reboot -nic none \
    -kernel images/out/aarch64/vmlinux \
    -append "keep_bootcon console=ttyS0 reboot=k panic=1 root=/dev/vda ro init=/sbin/flame-init …" \
    -drive if=none,file=<copy of rootfs.ext4>,format=raw,readonly=on,id=rootfs \
    -device virtio-blk-device,drive=rootfs \
    -chardev file,id=con,path=console.log -device pci-serial,chardev=con
  ```

- Result: the pinned kernel (6.1.155, digest in `images/pins.env`) and rootfs boot under
  emulation, `flame-init` runs as PID 1 about 2 s after the kernel starts, and the guest's
  restart ends QEMU with exit 0. The whole run takes about 3 s of wall time. Rerun with
  `agent_work/scripts/qemu-arm64-probe.sh`.
- The console must be the PCI serial port. The kernel's own config (it carries
  `/proc/config.gz`) says `CONFIG_SERIAL_8250_PCI=y`, `CONFIG_PCI_HOST_GENERIC=y`,
  `CONFIG_VIRTIO_MMIO=y`, `CONFIG_VIRTIO_CONSOLE=y` and
  `# CONFIG_SERIAL_AMBA_PL011 is not set`. With QEMU's default PL011 (`-nographic`,
  `console=ttyAMA0`, even with `earlycon=pl011,0x9000000`) the guest boots and prints
  nothing at all. `console=hvc0` on a `virtconsole` also works but loses the first second
  of kernel messages; `ttyS0` keeps the boot arguments the same as under Firecracker.
- `-nic none` is required: without it QEMU exits with `failed to find romfile
  "efi-virtio.rom"`, because the ROM package is only a recommended dependency.
- What this leg proves: the arm64 kernel, rootfs and `flame-init` work together. What it
  does not: Firecracker, KVM, or any real interrupt controller.
- Not yet done: attaching the input and output drives and checking the commit record.
  That is the driver for `make demo-s1-arm64`; until it exists that target reports
  `PENDING`.
