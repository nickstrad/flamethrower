#!/usr/bin/env bash
# build-images.sh — build the Flamethrower guest image for one or both architectures.
#
# Usage: images/build-images.sh [x86_64|aarch64|all]   (default: the host architecture)
# Output: images/out/<arch>/{vmlinux,rootfs.ext4,image.json}. Idempotent: an existing
# output whose stamp matches the inputs is kept.
#
# The image is the pinned Firecracker CI kernel plus an Alpine minirootfs with
# flame-init at /sbin/flame-init, packed with `mkfs.ext4 -d` (no loop mount). This
# script never executes code of the target architecture: it downloads, verifies,
# extracts and cross-compiles only.
set -euo pipefail
ROOT=$(cd "$(dirname "$0")/.." && pwd)
# shellcheck disable=SC1091
source "$ROOT/images/pins.env"
CACHE=${FLAME_IMAGE_CACHE:-/var/tmp/flamethrower-image-cache}
OUT=$ROOT/images/out
mkdir -p "$CACHE" "$OUT"

want=${1:-$(uname -m)}
case "$want" in all) arches="x86_64 aarch64" ;; x86_64|aarch64) arches=$want ;; *) echo "unknown arch $want" >&2; exit 2 ;; esac

fetch() { # url sha256 dest
  local url=$1 sum=$2 dest=$3
  if [ -f "$dest" ] && echo "$sum  $dest" | sha256sum -c --quiet - 2>/dev/null; then return 0; fi
  curl -sfL --retry 3 -o "$dest.part" "$url"
  echo "$sum  $dest.part" | sha256sum -c --quiet - || { echo "digest mismatch for $url" >&2; exit 1; }
  mv "$dest.part" "$dest"
}

for arch in $arches; do
  up=$(echo "$arch" | tr a-z A-Z)
  ksum_var=KERNEL_SHA256_$up; ksum=${!ksum_var}
  asum_var=ALPINE_SHA256_$up; asum=${!asum_var}
  goarch=amd64; [ "$arch" = aarch64 ] && goarch=arm64
  d=$OUT/$arch; mkdir -p "$d"

  kernel=$CACHE/$KERNEL_NAME-$arch
  local_kernel=$FC_PREFIX/images/$arch/$KERNEL_NAME
  if [ -f "$local_kernel" ] && echo "$ksum  $local_kernel" | sha256sum -c --quiet - 2>/dev/null; then
    cp "$local_kernel" "$kernel"
  else
    fetch "$FC_CI_URL/$arch/$KERNEL_NAME" "$ksum" "$kernel"
  fi
  alp=$CACHE/alpine-minirootfs-$ALPINE_VERSION-$arch.tar.gz
  fetch "$ALPINE_URL/$arch/alpine-minirootfs-$ALPINE_VERSION-$arch.tar.gz" "$asum" "$alp"

  init=$d/flame-init
  (cd "$ROOT" && CGO_ENABLED=0 GOOS=linux GOARCH=$goarch go build -trimpath -ldflags '-s -w' -o "$init" ./cmd/flame-init)
  initsum=$(sha256sum "$init" | cut -d' ' -f1)
  stamp="kernel=$ksum alpine=$asum init=$initsum"
  if [ -f "$d/stamp" ] && [ "$(cat "$d/stamp")" = "$stamp" ] && [ -f "$d/rootfs.ext4" ]; then
    echo "images: $arch up to date"; continue
  fi

  tree=$(mktemp -d /tmp/flamethrower-rootfs.XXXXXX)
  trap 'rm -rf "$tree"' EXIT
  tar -xzf "$alp" -C "$tree"
  install -m 0755 "$init" "$tree/sbin/flame-init"
  mkdir -p "$tree/work" "$tree/proc" "$tree/sys" "$tree/dev" "$tree/tmp"
  rm -f "$d/rootfs.ext4.part"
  truncate -s 64M "$d/rootfs.ext4.part"
  mkfs.ext4 -q -F -L flameroot -d "$tree" -E root_owner=0:0 "$d/rootfs.ext4.part"
  mv "$d/rootfs.ext4.part" "$d/rootfs.ext4"
  cp "$kernel" "$d/vmlinux"
  rm -rf "$tree"; trap - EXIT

  if [ "$arch" = x86_64 ]; then
    args="console=ttyS0 reboot=k panic=1 pci=off quiet loglevel=1 sysctl.vm.panic_on_oom=1"
  else
    args="keep_bootcon console=ttyS0 reboot=k panic=1 quiet loglevel=1 sysctl.vm.panic_on_oom=1"
  fi
  ks=$(sha256sum "$d/vmlinux" | cut -d' ' -f1); rs=$(sha256sum "$d/rootfs.ext4" | cut -d' ' -f1)
  cat > "$d/image.json" <<JSON
{"arch":"$arch","kernel":"vmlinux","kernel_sha256":"$ks","rootfs":"rootfs.ext4","rootfs_sha256":"$rs","boot_args":"$args","init_contract":1}
JSON
  echo "$stamp" > "$d/stamp"
  echo "images: built $arch (rootfs sha256:$rs)"
done
