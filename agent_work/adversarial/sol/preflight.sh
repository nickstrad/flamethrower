#!/usr/bin/env bash
set -euo pipefail
S=agent_work/adversarial/sol
. images/pins.env
IMG=images/out/x86_64
make -s cross
for a in flame-linux-amd64 flame-linux-arm64 flame-agent-linux-amd64 flame-agent-linux-arm64 flame-init-linux-amd64 flame-init-linux-arm64; do
 file "dist/$a" | tee -a "$S/evidence/static.log" | grep -q 'statically linked'
done
bash agent_work/scripts/check-imports.sh
args=(preflight --json --firecracker "$FC_PREFIX/bin/firecracker" --firecracker-sha256 "$FC_BIN_SHA256_X86_64" --kernel "$IMG/vmlinux" --kernel-sha256 "$KERNEL_SHA256_X86_64" --rootfs "$IMG/rootfs.ext4" --rootfs-sha256 "$(sha256sum < "$IMG/rootfs.ext4" | cut -d' ' -f1)" --image-dir "$IMG")
# Preflight boots VMs; take the same gate as all VM drivers. Runners take standard slots.
exec 9>/run/lock/flamethrower-gate.lock
flock 9
for variant in healthy wrong-kernel closed-s3 recovered; do
 endpoint=$FLAME_S3_ENDPOINT
 trial=("${args[@]}")
 if [ "$variant" = wrong-kernel ]; then trial+=(--kernel-sha256 "0${KERNEL_SHA256_X86_64:1}"); fi
 if [ "$variant" = closed-s3 ]; then endpoint=http://127.0.0.1:38999; fi
 set +e
 FLAME_S3_ENDPOINT=$endpoint dist/flame-linux-amd64 "${trial[@]}" > "$S/evidence/preflight-$variant.json"
 rc=$?
 set -e
 jq '{verdict,rows}' "$S/evidence/preflight-$variant.json"
 if [ "$variant" = healthy ] || [ "$variant" = recovered ]; then
   jq -e '.verdict=="PASS" and all(.rows[]; .status=="PASS" or .status=="INFO")' "$S/evidence/preflight-$variant.json"
   [ "$rc" = 0 ]
 else
   jq -e '.verdict!="PASS" and any(.rows[]; .status=="FAIL")' "$S/evidence/preflight-$variant.json"
   [ "$rc" != 0 ]
 fi
done

# The published choice must be backed by every launcher qualification row.
python3 - "$S/evidence/preflight-healthy.json" <<'PYCODE'
import json,pathlib,sys
report=json.load(open(sys.argv[1]));rows=report['rows']
for prefix in ['sdk:','config-file:']:
 selected=[r for r in rows if r['name'].startswith(prefix)]
 assert len(selected)==5 and all(r['status']=='PASS' for r in selected),selected
note=pathlib.Path('docs/knowledge/launcher-qualification.md').read_text()
assert 'both qualify' in note and 'SDK is the default launcher' in note
source=pathlib.Path('internal/cli/local_linux.go').read_text()
assert 'f.StringVar(&launcher, "launcher", "sdk"' in source
print('published SDK default matches both qualified launchers')
PYCODE
jq -e '.rows | any(.name=="guest kernel" and .status=="FAIL")' "$S/evidence/preflight-wrong-kernel.json"
jq -e '.rows | any(.name=="object store" and .status=="FAIL")' "$S/evidence/preflight-closed-s3.json"
