#!/usr/bin/env bash
# demo-s5.sh — slice 5 harness: mixed architectures (PLAN.md slice 5 and section 9).
#
# Prints three ARM results separately: cross-build, emulated guest, native Firecracker.
# On vm-1 alone (the Pis are down), the cluster legs run with one x86 node, started the
# way a Pi runs it: as a systemd service with Delegate=yes (a transient unit using
# deploy/systemd's settings) and --cgroup-root self.
# Oracle: every attempt ran on a node whose architecture is in the job's effective set; a
# job pinned to an architecture with no node stays PENDING with no_eligible_node; a job
# pinned to an architecture the image lacks is refused at submit; the arm64 artifacts and
# image are ARM code built without executing any. The emulated leg needs
# qemu-system-aarch64 (PLAN.md 11 q5) and the native leg a Pi (section 9): until then each
# prints PENDING and the verdict is PENDING, never PASS.
set -u
. "$(dirname "$0")/lib-demo.sh"
cd "$REPO"
demo_init demo-s5
FAIL=0
PENDING=()
ok() { echo "  PASS $*"; }
no() { echo "  FAIL $*"; FAIL=1; }
sql() { psql "$FLAME_PG_URL" -qAt -F' ' -c "set search_path=$RUNID; $1" 2>&1 | grep -v '^SET$'; }
echo "== demo-s5: mixed architectures (schema/prefix $RUNID)"

echo "-- ARM leg 1: cross-build"
make -s cross >/dev/null || no "make cross"
for a in flame flame-agent flame-init flamed; do
  file "dist/$a-linux-arm64" | grep -q 'ARM aarch64.*statically linked' && ok "dist/$a-linux-arm64 is static aarch64" || no "dist/$a-linux-arm64"
done
[ -f images/out/aarch64/image.json ] || images/build-images.sh aarch64 >/dev/null
file images/out/aarch64/vmlinux | grep -q 'ARM64' && ok "aarch64 guest kernel (pinned digest checked by build-images.sh)" || no "aarch64 kernel"
init_type=$(debugfs -R 'cat /sbin/flame-init' images/out/aarch64/rootfs.ext4 2>/dev/null | file -b - | cut -d, -f1-2)
echo "$init_type" | grep -q aarch64 && ok "flame-init inside the aarch64 rootfs: $init_type" || no "flame-init in rootfs: $init_type"

echo "-- ARM leg 2: emulated guest"
if command -v qemu-system-aarch64 >/dev/null; then
  bash scripts/demo-s1-arm64.sh | sed 's/^/  /'; PENDING+=("emulated arm64")
else
  echo "  PENDING qemu-system-aarch64 not installed (PLAN.md 11 q5)"; PENDING+=("emulated arm64")
fi

echo "-- ARM leg 3: native Firecracker on a Pi"
echo "  PENDING the Pi cluster is offline; runbook: PLAN.md section 9"; PENDING+=("native arm64")

echo "-- cluster legs on vm-1 (one amd64 node, run as a systemd service)"
docker compose up -d --wait >/dev/null 2>&1 || { no "compose up"; verdict 1; exit 1; }
bin/flamed migrate >/dev/null && start_flamed || { verdict 1; exit 1; }
UNIT=flame-agent-$RUNID
mkdir -p "$W/state"
systemd-run --quiet --unit "$UNIT" -p Delegate=yes -p KillMode=mixed -p TimeoutStopSec=90 \
  -p RestartPreventExitStatus=3 --setenv=FLAME_URL="$FLAME_URL" --setenv=FLAME_JOIN_TOKEN="$FLAME_JOIN_TOKEN" \
  --setenv=FLAME_STATE_DIR="$W/state/svc" --setenv=FLAME_NODE_NAME="$RUNID-x86" --setenv=FLAME_VCPUS=2 \
  --setenv=FLAME_MEM_MIB=1024 "$REPO/bin/flame-agent" --cgroup-root self \
  && ok "agent started as transient unit $UNIT (Delegate=yes)" || no "systemd-run"
trap 'systemctl stop "$UNIT" >/dev/null 2>&1; demo_cleanup' EXIT
$FLAME image push demo:multi images/out/x86_64 images/out/aarch64 | sed 's/^/  image /'
$FLAME image push demo:x86 images/out/x86_64 | sed 's/^/  image /'
$FLAME image get demo:multi 2>/dev/null | grep -E 'amd64|arm64' | sed 's/^/  /'
for _ in $(seq 1 50); do [ -n "$(sql "select 1 from nodes where state='ACTIVE'")" ] && break; sleep 0.2; done

sub() { $FLAME job submit "$@" 2>&1 >/dev/null | sed -n 's/^job_id //p' | head -1; }
J_ANY=$(sub --image demo:multi -- sh -c 'uname -m > out/arch')
J_AMD=$(sub --image demo:multi --arch amd64 -- sh -c 'uname -m > out/arch')
J_ARM=$(sub --image demo:multi --arch arm64 -- sh -c 'uname -m > out/arch')
if out=$($FLAME job submit --image demo:x86 --arch arm64 -- true 2>&1); then no "x86-only image accepted an arm64 job"
else ok "job pinned to arm64 on an x86-only image refused at submit: $(echo "$out" | tail -1)"; fi
for j in $J_ANY $J_AMD; do timeout 120 $FLAME job wait "$j" >/dev/null 2>&1; done
for j in $J_ANY $J_AMD; do
  $FLAME job result "$j" --extract "$W/out-$j" >/dev/null 2>&1
  got=$(cat "$W/out-$j/arch" 2>/dev/null)
  [ "$(sql "select state from jobs where job_id='$j'")" = SUCCEEDED ] && [ "$got" = x86_64 ] \
    && ok "job $j ($(sql "select array_to_string(archs,',') from jobs where job_id='$j'")) ran on amd64; guest uname -m = $got" || no "job $j: $got"
done
sleep 3
w=$($FLAME job get "$J_ARM" 2>&1 | head -1)
echo "$w" | grep -q 'PENDING (no_eligible_node)' && ok "arm64-pinned job waits: $w" || no "arm64 job: $w"
n=$(sql "select count(*) from attempts a join nodes n using (node_id) join jobs j using (job_id) where not (n.arch = any (j.archs))")
[ "$n" = 0 ] && ok "every attempt ran on a node whose arch is in the job's effective set" || no "$n attempts on a wrong-arch node"
$FLAME job cancel "$J_ARM" >/dev/null 2>&1
CG=$(systemctl show -p ControlGroup --value "$UNIT")
ls -d /sys/fs/cgroup$CG/agent-* >/dev/null 2>&1 && ok "attempt cgroups were created under the unit's delegated cgroup $CG" || no "no agent cgroup under $CG"
systemctl stop "$UNIT"
st=$(sql "select state from nodes where name='$RUNID-x86'")
[ "$st" = LEFT ] && ok "systemctl stop drained and deregistered the node (LEFT)" || no "node is $st after stop"
$FLAME debug audit >/dev/null && ok "audit (every job terminal, bucket agrees)" || no "audit"
if [ $FAIL != 0 ]; then verdict 1; exit 1; fi
echo "VERDICT: PENDING ($(IFS=,; echo "${PENDING[*]}" | sed 's/,/, /g'))"
exit 0
