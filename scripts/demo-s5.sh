#!/usr/bin/env bash
# demo-s5.sh — slice 5 harness: architecture-aware placement and agent packaging
# (PLAN.md slice 5). The platform is x86_64 only (PLAN.md D26).
#
# The cluster runs one amd64 node on vm-1, started the way a production node runs it: the
# shipped unit deploy/systemd/flame-agent.service, installed as a runtime unit with only
# its three host paths changed (the binary, the environment file and the state directory
# name; the diff is printed), and an environment file made from agent.env.example. The
# agent runs with its defaults, so every VMM is jailed (PLAN.md D36): a running VMM is
# checked to run as the jail uid inside the unit's cgroup.
# Oracle: every attempt ran on a node whose architecture is in the job's effective set; a
# job no node can hold (more vCPUs than the node has) stays PENDING with no_eligible_node
# and is never dispatched; a job pinned to an architecture the platform does not support
# is refused at submit for its architecture and leaves no row and no spec (section 2.1);
# stopping the service drains and deregisters the node; the VMM of a running attempt is
# under the unit's cgroup and runs as the jail uid 64000, not root.
# Negative legs: a planted wrong-arch attempt is counted by the arch query; the listing
# that shows the refused job absent does show an accepted one.
set -u
. "$(dirname "$0")/lib-demo.sh"
cd "$REPO"
demo_init demo-s5
FAIL=0
ok() { echo "  PASS $*"; }
no() { echo "  FAIL $*"; FAIL=1; }
sql() { psql "$FLAME_PG_URL" -qAt -F' ' -c "set search_path=$RUNID; $1" 2>&1 | grep -v '^SET$'; }
echo "== demo-s5: architecture-aware placement and agent packaging (schema/prefix $RUNID)"

echo "-- one amd64 node on vm-1, run as a systemd service"
"$REPO/scripts/deps-up.sh" >/dev/null 2>&1 || { no "compose up"; verdict 1; exit 1; }
bin/flamed migrate >/dev/null && start_flamed || { verdict 1; exit 1; }
UNIT=flame-agent-$RUNID
mkdir -p "$W/state"
# The shipped unit with its host paths pointed at this run (runtime units live in
# /run/systemd/system and are gone at reboot); everything else is as shipped.
UNITFILE=/run/systemd/system/$UNIT.service
sed -e "s|^ExecStart=/opt/flamethrower/bin/flame-agent |ExecStart=$REPO/bin/flame-agent |" \
    -e "s|^EnvironmentFile=/etc/flamethrower/agent.env|EnvironmentFile=$W/agent.env|" \
    -e "s|^StateDirectory=flamethrower/agent|StateDirectory=flamethrower/$UNIT|" \
    deploy/systemd/flame-agent.service > "$W/unit"
diff deploy/systemd/flame-agent.service "$W/unit" | sed -n 's/^> /  unit (changed line): /p'
[ "$(diff deploy/systemd/flame-agent.service "$W/unit" | grep -c '^>')" = 3 ] && ok "the shipped unit, three host paths changed" || no "the unit differs from deploy/systemd/flame-agent.service in more or fewer than its three host paths"
# The environment file from agent.env.example, values set for this run (Firecracker is
# vm-1's read-only /opt/lab-firecracker pair, PLAN.md 6.1, not an install-node.sh
# install); the jailer lines stay commented out, so the agent's default applies (on).
sed -e "s|^FLAME_URL=.*|FLAME_URL=$FLAME_URL|" -e "s|^FLAME_JOIN_TOKEN=.*|FLAME_JOIN_TOKEN=$FLAME_JOIN_TOKEN|" \
    -e "s|^FLAME_STATE_DIR=.*|FLAME_STATE_DIR=/var/lib/flamethrower/$UNIT|" \
    -e "s|^# FLAME_NODE_NAME=.*|FLAME_NODE_NAME=$RUNID-x86|" -e "s|^# FLAME_VCPUS=.*|FLAME_VCPUS=2|" \
    -e "s|^# FLAME_MEM_MIB=.*|FLAME_MEM_MIB=1024|" \
    -e "s|^FLAME_FIRECRACKER=.*|FLAME_FIRECRACKER=/opt/lab-firecracker/bin/firecracker|" deploy/systemd/agent.env.example > "$W/agent.env"
chmod 0600 "$W/agent.env"
grep -q '^FLAME_JAILER' "$W/agent.env" && no "agent.env sets FLAME_JAILER: the default is not what runs" || ok "agent.env leaves the jailer at its default (on)"
install -m 0644 "$W/unit" "$UNITFILE" && systemctl daemon-reload && systemctl start "$UNIT" \
  && ok "agent started as unit $UNIT from the shipped unit file" || no "systemctl start $UNIT"
trap 'systemctl stop "$UNIT" >/dev/null 2>&1; rm -f "$UNITFILE"; systemctl daemon-reload; rm -rf "/var/lib/flamethrower/$UNIT"; demo_cleanup' EXIT
$FLAME image push demo:x86 images/out/x86_64 | sed 's/^/  image /'
$FLAME image get demo:x86 2>/dev/null | grep -E 'amd64' | sed 's/^/  /'
for _ in $(seq 1 50); do [ -n "$(sql "select 1 from nodes where state='ACTIVE'")" ] && break; sleep 0.2; done

sub() { $FLAME job submit "$@" 2>&1 >/dev/null | sed -n 's/^job_id //p' | head -1; }
J_ANY=$(sub --image demo:x86 -- sh -c 'uname -m > out/arch')
J_AMD=$(sub --image demo:x86 --arch amd64 -- sh -c 'uname -m > out/arch')
J_BIG=$(sub --image demo:x86 --vcpus 4 -- sh -c 'uname -m > out/arch')
J_SLOW=$(sub --image demo:x86 -- sh -c 'sleep 5; uname -m > out/arch')
if out=$($FLAME job submit --image demo:x86 --arch riscv64 -- true 2>&1); then no "a job pinned to an unsupported architecture was accepted"
elif tail -1 <<<"$out" | grep -q 'arch must be any or amd64'; then ok "job pinned to an unsupported architecture refused at submit: $(echo "$out" | tail -1)"
else no "refused, but not for its architecture: $(tail -1 <<<"$out")"; fi
J_REF=$(sed -n 's/^job_id //p' <<<"$out" | head -1)
# D36: while the slow job runs, its VMM is in the unit's cgroup and runs as the jail uid.
CG=$(systemctl show -p ControlGroup --value "$UNIT")
seen=""; for _ in $(seq 1 600); do seen=$(vmm_uids "/sys/fs/cgroup$CG"); [ -n "$seen" ] && break; sleep 0.1; done
if [ -z "$seen" ]; then no "no running VMM seen under the unit's cgroup $CG"
elif ! grep -qv ':64000$' <<<"$seen"; then ok "the VMM under the unit runs jailed, as uid 64000 (pid:uid $(tr '\n' ' ' <<<"$seen"))"
else no "a VMM under the unit is not jailed (pid:uid $(tr '\n' ' ' <<<"$seen"))"; fi
journalctl -q -u "$UNIT" -o cat 2>/dev/null | grep -m1 '"flame-agent starting"' | grep -q '"jailer":"/opt/lab-firecracker/bin/jailer"' \
  && ok "the agent logged the jailer beside its Firecracker as in use" || no "the agent's start line does not name the jailer: $(journalctl -q -u "$UNIT" -o cat 2>/dev/null | grep -m1 'flame-agent starting')"
for j in $J_ANY $J_AMD $J_SLOW; do timeout 120 $FLAME job wait "$j" >/dev/null 2>&1; done
for j in $J_ANY $J_AMD $J_SLOW; do
  $FLAME job result "$j" --extract "$W/out-$j" >/dev/null 2>&1
  got=$(cat "$W/out-$j/arch" 2>/dev/null)
  [ "$(sql "select state from jobs where job_id='$j'")" = SUCCEEDED ] && [ "$got" = x86_64 ] \
    && ok "job $j ($(sql "select array_to_string(archs,',') from jobs where job_id='$j'")) ran on amd64; guest uname -m = $got" || no "job $j: $got"
done
sleep 3
w=$($FLAME job get "$J_BIG" 2>&1 | head -1)
echo "$w" | grep -q 'PENDING (no_eligible_node)' && ok "4-vCPU job on a 2-vCPU node waits: $w" || no "4-vCPU job: $w"
# The refusal wrote nothing (no row, no spec.json).
BUCKET=$($FLAME debug bucket-ls jobs/)
[ -n "$J_REF" ] && [ "$(sql "select count(*) from jobs where job_id='$J_REF'")" = 0 ] && ! grep -q "jobs/$J_REF/" <<<"$BUCKET" \
  && ok "the refused job $J_REF has no row and no spec.json" || no "the refused job '$J_REF' left something"
grep -q "jobs/$J_ANY/spec.json" <<<"$BUCKET" && neg_ok "the same listing does show an accepted job" || neg_bad "the listing does not show accepted job $J_ANY"
n=$(sql "select count(*) from attempts where job_id='$J_BIG'")
[ "$n" = 0 ] && ok "the 4-vCPU job was never dispatched" || no "$n attempts for the 4-vCPU job"
ARCH_Q="select count(*) from attempts a join nodes n using (node_id) join jobs j using (job_id) where not (n.arch = any (j.archs))"
na=$(sql "select count(*) from attempts"); n=$(sql "$ARCH_Q")
[ "$n" = 0 ] && [ "$na" -ge 3 ] && ok "every attempt ($na) ran on a node whose arch is in the job's effective set" || no "$n of $na attempts on a wrong-arch node"
bad=$(psql "$FLAME_PG_URL" -qAt <<SQL 2>&1 | grep -v '^SET$'
set search_path=$RUNID;
begin;
update jobs set archs = '{}' where job_id = '$J_ANY';
$ARCH_Q;
rollback;
SQL
)
[ "$bad" -ge 1 ] && neg_ok "an attempt on a node outside the job's arch set is counted" || neg_bad "the arch query missed a planted wrong-arch attempt ($bad)"
$FLAME job cancel "$J_BIG" >/dev/null 2>&1
ls -d /sys/fs/cgroup$CG/agent-* >/dev/null 2>&1 && ok "attempt cgroups were created under the unit's delegated cgroup $CG" || no "no agent cgroup under $CG"
systemctl stop "$UNIT"
st=$(sql "select state from nodes where name='$RUNID-x86'")
[ "$st" = LEFT ] && ok "systemctl stop drained and deregistered the node (LEFT)" || no "node is $st after stop"
$FLAME debug audit >/dev/null && ok "audit (every job terminal, bucket agrees)" || no "audit"
verdict $FAIL; exit $FAIL
