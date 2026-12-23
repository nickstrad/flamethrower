#!/usr/bin/env bash
# kvm-smoke.sh — can this host, from this execution context, boot a Firecracker microVM?
#
# Usage: agent_work/scripts/kvm-smoke.sh [KERNEL] [ROOTFS] [SECONDS]
# Defaults: the shared read-only images in /var/lib/firecracker, 12 seconds.
# Exit 0 and "VERDICT: PASS" if the guest kernel started and the marker text
# appeared on the serial console; exit 1 otherwise. The rootfs is copied first;
# the shared image is never booted writable. The VM is stopped by `timeout`
# acting on its own child, never by name or pattern.
set -u
KERNEL=${1:-/var/lib/firecracker/vmlinux.bin}
ROOTFS=${2:-/var/lib/firecracker/hello-rootfs.ext4}
SECS=${3:-12}
MARKER=${KVM_SMOKE_MARKER:-login:}

fail() { echo "FAIL: $*"; echo "VERDICT: FAIL"; exit 1; }

echo "host: $(uname -m), kernel $(uname -r), page size $(getconf PAGESIZE)"
command -v firecracker >/dev/null || fail "firecracker not on PATH"
echo "firecracker: $(firecracker --version 2>/dev/null | head -1)"
[ -e /dev/kvm ] || fail "/dev/kvm does not exist (in a sandbox? check from the host)"
[ -r /dev/kvm ] && [ -w /dev/kvm ] || fail "/dev/kvm exists but is not readable and writable by $(id -un)"
[ -r "$KERNEL" ] || fail "kernel not readable: $KERNEL"
[ -r "$ROOTFS" ] || fail "rootfs not readable: $ROOTFS"

case "$(uname -m)" in
  x86_64)  ARGS="console=ttyS0 reboot=k panic=1 pci=off" ;;
  aarch64) ARGS="keep_bootcon console=ttyS0 reboot=k panic=1" ;;
  *) fail "unsupported architecture $(uname -m)" ;;
esac

DIR=$(mktemp -d /tmp/flamethrower-kvm-smoke.XXXXXX) || fail "mktemp"
trap 'rm -rf "$DIR"' EXIT
cp "$ROOTFS" "$DIR/rootfs.ext4" || fail "copy rootfs"
cat > "$DIR/vm.json" <<JSON
{"boot-source":{"kernel_image_path":"$KERNEL","boot_args":"$ARGS"},
 "drives":[{"drive_id":"rootfs","path_on_host":"$DIR/rootfs.ext4","is_root_device":true,"is_read_only":false}],
 "machine-config":{"vcpu_count":1,"mem_size_mib":128}}
JSON

timeout "$SECS" firecracker --no-api --config-file "$DIR/vm.json" < /dev/null > "$DIR/boot.log" 2>&1
RC=$?
echo "firecracker exit: $RC (124 = stopped by the ${SECS}s timeout, expected for an image that waits at a prompt)"
grep -a -m1 "Linux version" "$DIR/boot.log" || { tail -5 "$DIR/boot.log"; fail "guest kernel did not start"; }
if grep -a -q "$MARKER" "$DIR/boot.log"; then
  echo "marker '$MARKER' seen on the serial console"
  echo "VERDICT: PASS"
else
  tail -5 "$DIR/boot.log"
  fail "guest kernel started but marker '$MARKER' never appeared"
fi
