#!/usr/bin/env bash
# qemu-arm64-probe.sh — boot the pinned arm64 guest kernel and rootfs under
# qemu-system-aarch64 with the profile pinned in PLAN.md section 9, and report whether
# flame-init ran as PID 1 and the guest restarted cleanly. It attaches no input or output
# drive, so flame-init stops at "open input drive": this checks the profile, not the guest
# protocol (that is `make demo-s1-arm64`). Takes one host-wide VM slot lock while it runs.
#
# Usage: agent_work/scripts/qemu-arm64-probe.sh [IMAGE_DIR] [SECONDS]
#   IMAGE_DIR  default images/out/aarch64 (built by images/build-images.sh aarch64)
#   SECONDS    boot timeout, default 120
set -euo pipefail

repo="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)"
image_dir="${1:-$repo/images/out/aarch64}"
limit="${2:-120}"
slots=/run/lock/flamethrower-vm-slots

command -v qemu-system-aarch64 >/dev/null || { echo "VERDICT: PENDING (qemu-system-aarch64 not installed)"; exit 0; }
[[ -f "$image_dir/vmlinux" && -f "$image_dir/rootfs.ext4" ]] || { echo "no vmlinux or rootfs.ext4 in $image_dir; run images/build-images.sh aarch64" >&2; exit 2; }

work="$(mktemp -d /tmp/flamethrower-qemu-probe.XXXXXX)"
trap 'rm -rf -- "$work"' EXIT
cp -- "$image_dir/rootfs.ext4" "$work/rootfs.ext4"

mkdir -p "$slots"
locked=false
for n in 0 1 2 3; do
  exec {fd}>"$slots/slot-$n"
  if flock -n "$fd"; then locked=true; break; fi
  exec {fd}>&-
done
"$locked" || { echo "all four VM slots are busy; try again later" >&2; exit 2; }

status=0
timeout "$limit" qemu-system-aarch64 -machine virt -cpu cortex-a72 -m 256 -smp 1 \
  -display none -monitor none -no-reboot -nic none \
  -kernel "$image_dir/vmlinux" \
  -append "keep_bootcon console=ttyS0 reboot=k panic=1 root=/dev/vda ro init=/sbin/flame-init flame.attempt=00000000000000000000000000000001 flame.scratch_mib=16" \
  -drive if=none,file="$work/rootfs.ext4",format=raw,readonly=on,id=rootfs -device virtio-blk-device,drive=rootfs \
  -chardev file,id=con,path="$work/console.log" -device pci-serial,chardev=con \
  </dev/null >"$work/qemu.err" 2>&1 || status=$?

ok=true
check() { if grep -aq -- "$2" "$work/console.log" 2>/dev/null; then echo "  ok   $1"; else echo "  FAIL $1"; ok=false; fi; }
echo "== qemu-arm64-probe: $(qemu-system-aarch64 --version | head -1)"
check "kernel started"                    'Linux version 6.1.155'
check "console is ttyS0 on a PCI 16550"   'ttyS0 at I/O .* is a 16550A'
check "rootfs mounted read-only on vda"   'Mounted root (ext4 filesystem) readonly'
check "flame-init ran as init"            'Run /sbin/flame-init as init process'
check "flame-init reached the input drive" 'flame-init: open input drive'
check "guest restarted"                   'reboot: Restarting system'
if [[ "$status" == 0 ]]; then echo "  ok   qemu exit 0"; else echo "  FAIL qemu exit $status"; sed 's/^/       /' "$work/qemu.err" | head -5; ok=false; fi
if "$ok"; then echo "VERDICT: PASS"; else echo "VERDICT: FAIL"; tail -n 15 "$work/console.log" 2>/dev/null | sed 's/^/  | /'; exit 1; fi
