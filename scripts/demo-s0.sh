#!/usr/bin/env bash
# demo-s0.sh — slice 0 harness: ground truth and skeleton (PLAN.md slice 0).
#
# Cross-builds one static artifact per architecture, checks each is static, then runs the
# amd64 artifact's `preflight --json` against the pinned Firecracker pair, the built image
# (explicit kernel and rootfs paths and digests) and the compose services.
# Oracle: every row is PASS, FAIL or PENDING with evidence; VERDICT is PASS only if every
# x86 row passed. The rows slice 0 names must all be present (a missing row is not a
# passing one). Then `--remote` (section 4.2) against a flamed this run starts. Negative
# legs: a dynamically linked binary fails the static check; a wrong Firecracker, kernel or
# rootfs digest makes its row FAIL and the verdict FAIL; `--remote` against a port nothing
# listens on fails. Known deviation, not hidden: two rows are INFO, which the oracle does
# not name (agent_work/questions/2026-12-23-preflight-info-rows.md).
# Prints VERDICT: PASS / FAIL.
set -u
. "$(dirname "$0")/lib-demo.sh"
cd "$REPO"
demo_init demo-s0
FAIL=0
echo "== demo-s0: ground truth and skeleton ($(uname -m))"
make -s cross >/dev/null || { echo "  FAIL cross-build"; echo "VERDICT: FAIL"; exit 1; }
is_static() { file "$1" | grep -q 'statically linked'; }
is_static /bin/ls && neg_bad "/bin/ls (dynamic) passed the static check" || neg_ok "the static check rejects a dynamically linked binary (/bin/ls)"
for a in flame-linux-amd64 flame-linux-arm64 flame-agent-linux-amd64 flame-agent-linux-arm64 flame-init-linux-amd64 flame-init-linux-arm64; do
  if is_static "dist/$a"; then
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
DEMO_BUCKET=$FLAME_S3_BUCKET   # demo_cleanup deletes this run's prefix there
export FLAME_S3_BUCKET=flamethrower-preflight
J=$W/preflight.json
ROOTSUM=$(sha256sum < "$IMG/rootfs.ext4" | cut -d' ' -f1)
ZERO=$(printf '0%.0s' $(seq 1 64))
# preflight FC_SHA KERNEL_SHA ROOTFS_SHA [flags]
preflight() {
  local fc=$1 k=$2 r=$3; shift 3
  dist/flame-linux-amd64 preflight --json \
    --firecracker "$FC_PREFIX/bin/firecracker" --firecracker-sha256 "$fc" \
    --kernel "$IMG/vmlinux" --kernel-sha256 "$k" \
    --rootfs "$IMG/rootfs.ext4" --rootfs-sha256 "$r" \
    --image-dir "$IMG" "$@"
}
preflight "$FC_BIN_SHA256_X86_64" "$KERNEL_SHA256_X86_64" "$ROOTSUM" > "$J"
jq -r '.rows[] | "  \(.status|.[0:7]|ascii_upcase) \(.name) — \(.evidence)"' "$J"
V=$(jq -r .verdict "$J")
echo "  preflight verdict: $V ($(jq -r .elapsed "$J"))"
[ "$V" = PASS ] || FAIL=1

# The rows PLAN.md slice 0 names, each present and passed.
rows_ok() { # FILE NAME...
  local f=$1 n; shift
  for n in "$@"; do
    jq -e --arg n "$n" 'any(.rows[]; .name == $n and .status == "PASS")' "$f" >/dev/null || { echo "  missing or not passed: $n"; return 1; }
  done
}
REQUIRED=(kvm 'firecracker binary' 'guest kernel' 'guest rootfs' 'cgroup v2' 'vm slot locks' postgres
  'object store: create-if-absent' 'object store: signed conditional PUT')
for l in sdk config-file; do
  REQUIRED+=("$l: two extra drives, verified output, clean power-off (exit 0), console capture"
    "$l: read-only rootfs, no network device" "$l: kill on cancel (through the cgroup)"
    "$l: kill on timeout" "$l: launch inside a per-attempt cgroup")
done
rows_ok "$J" "${REQUIRED[@]}" && echo "  PASS all ${#REQUIRED[@]} rows the slice names are present and passed" \
  || { echo "  FAIL a required row is missing or not passed"; FAIL=1; }
jq 'del(.rows[] | select(.name == "kvm"))' "$J" > "$W/no-kvm.json"
expect_fail "a report without the kvm row is not accepted" 'missing or not passed: kvm' rows_ok "$W/no-kvm.json" "${REQUIRED[@]}"
shape_ok() { jq -e '(.rows|length) > 0 and all(.rows[]; (.status|IN("PASS","FAIL","PENDING","INFO")) and (.evidence|length) > 0)' "$1" >/dev/null; }
shape_ok "$J" && echo "  PASS every row has a status and evidence ($(jq '[.rows[]|select(.status=="INFO")]|length' "$J") INFO rows, a recorded deviation)" \
  || { echo "  FAIL a row has no status or no evidence"; FAIL=1; }
jq '.rows[0].evidence = ""' "$J" > "$W/no-evidence.json"
shape_ok "$W/no-evidence.json" && neg_bad "a row without evidence was accepted" || neg_ok "a row without evidence is rejected"

echo "-- negative legs: wrong digests"
# bad_digest ROW FC_SHA KERNEL_SHA ROOTFS_SHA: that row FAILs, the verdict is FAIL, exit != 0.
bad_digest() {
  local row=$1; shift
  if preflight "$1" "$2" "$3" --skip-vm --no-services > "$W/neg.json" 2>/dev/null; then neg_bad "preflight exited 0 with a wrong $row digest"; return; fi
  jq -e --arg n "$row" '.verdict == "FAIL" and any(.rows[]; .name == $n and .status == "FAIL")' "$W/neg.json" >/dev/null \
    && neg_ok "a wrong digest makes '$row' FAIL and the verdict FAIL" \
    || neg_bad "wrong digest for $row: verdict $(jq -r .verdict "$W/neg.json"), rows $(jq -c '[.rows[]|select(.status=="FAIL")|.name]' "$W/neg.json")"
}
bad_digest 'firecracker binary' "$ZERO" "$KERNEL_SHA256_X86_64" "$ROOTSUM"
bad_digest 'guest kernel' "$FC_BIN_SHA256_X86_64" "$ZERO" "$ROOTSUM"
bad_digest 'guest rootfs' "$FC_BIN_SHA256_X86_64" "$KERNEL_SHA256_X86_64" "$ZERO"

echo "-- --remote (PLAN.md section 4.2), against a flamed started for this run"
export FLAME_S3_BUCKET=$DEMO_BUCKET
docker compose up -d --wait >/dev/null 2>&1 || { echo "  FAIL compose up"; verdict 1; exit 1; }
bin/flamed migrate >/dev/null && start_flamed || { verdict 1; exit 1; }
preflight "$FC_BIN_SHA256_X86_64" "$KERNEL_SHA256_X86_64" "$ROOTSUM" --skip-vm --no-services --remote --url "$FLAME_URL" > "$W/remote.json" 2>/dev/null
rows_ok "$W/remote.json" 'remote: DNS' 'remote: flamed reachable' 'remote: signed round trip' \
  && echo "  PASS remote rows: $(jq -r '.rows[]|select(.name=="remote: signed round trip")|.evidence' "$W/remote.json")" \
  || { echo "  FAIL remote rows"; jq -c '.rows[]|select(.name|startswith("remote"))' "$W/remote.json"; FAIL=1; }
remote_dead() { preflight "$FC_BIN_SHA256_X86_64" "$KERNEL_SHA256_X86_64" "$ROOTSUM" --skip-vm --no-services --remote --url http://127.0.0.1:1; }
expect_fail "--remote against a URL nothing listens on fails" '"status": *"FAIL"' remote_dead
[ $FAIL = 0 ] && echo "VERDICT: PASS" || echo "VERDICT: FAIL"
exit $FAIL
