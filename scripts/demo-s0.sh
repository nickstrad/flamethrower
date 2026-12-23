#!/usr/bin/env bash
# demo-s0.sh — slice 0 harness: ground truth and skeleton (PLAN.md slice 0).
#
# Cross-builds one static artifact per architecture, checks each is static, then runs the
# amd64 artifact's `preflight --json` against the pinned Firecracker pair, the built image
# (explicit kernel and rootfs paths and digests) and the compose services.
# Oracle: every row is PASS, FAIL or PENDING with evidence; VERDICT is PASS only if every
# x86 row passed. Prints VERDICT: PASS / FAIL.
set -u
cd "$(dirname "$0")/.."
FAIL=0
echo "== demo-s0: ground truth and skeleton ($(uname -m))"
make -s cross >/dev/null || { echo "  FAIL cross-build"; echo "VERDICT: FAIL"; exit 1; }
for a in flame-linux-amd64 flame-linux-arm64 flame-agent-linux-amd64 flame-agent-linux-arm64 flame-init-linux-amd64 flame-init-linux-arm64; do
  if file "dist/$a" | grep -q 'statically linked'; then
    printf '  PASS %-26s %s\n' "$a" "$(file -b "dist/$a" | cut -d, -f1-2)"
  else
    printf '  FAIL %-26s not static\n' "$a"; FAIL=1
  fi
done
IMG=images/out/x86_64
[ -f "$IMG/image.json" ] || make -s images >/dev/null
. images/pins.env
export FLAME_PG_URL=${FLAME_PG_URL:-'postgres://flame:flame-dev@127.0.0.1:25432/flame?sslmode=disable'}
export FLAME_S3_ENDPOINT=${FLAME_S3_ENDPOINT:-http://127.0.0.1:28333}
export FLAME_S3_ACCESS_KEY=${FLAME_S3_ACCESS_KEY:-flamed}
export FLAME_S3_SECRET_KEY=${FLAME_S3_SECRET_KEY:-flamed-dev-secret}
export FLAME_S3_BUCKET=${FLAME_S3_BUCKET:-flamethrower-preflight}
J=$(mktemp /tmp/flamethrower-demo-s0.XXXXXX.json); trap 'rm -f "$J"' EXIT
dist/flame-linux-amd64 preflight --json \
  --firecracker "$FC_PREFIX/bin/firecracker" --firecracker-sha256 "$FC_BIN_SHA256_X86_64" \
  --kernel "$IMG/vmlinux" --kernel-sha256 "$KERNEL_SHA256_X86_64" \
  --rootfs "$IMG/rootfs.ext4" --rootfs-sha256 "$(sha256sum < "$IMG/rootfs.ext4" | cut -d' ' -f1)" \
  --image-dir "$IMG" > "$J"
jq -r '.rows[] | "  \(.status|.[0:7]|ascii_upcase) \(.name) — \(.evidence)"' "$J"
V=$(jq -r .verdict "$J")
echo "  preflight verdict: $V ($(jq -r .elapsed "$J"))"
[ "$V" = PASS ] || FAIL=1
[ $FAIL = 0 ] && echo "VERDICT: PASS" || echo "VERDICT: FAIL"
exit $FAIL
