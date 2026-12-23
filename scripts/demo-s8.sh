#!/usr/bin/env bash
# demo-s8.sh — slice 8 harness: hardening (PLAN.md slice 8).
#
# 1. A node whose disk is filled to its reserve is offered no work, and takes work again
#    once the space comes back (its state dir is a small tmpfs mounted for the run).
# 2. A job that tries to exhaust memory and a fork bomb are both contained: each ends in a
#    terminal state inside its VM, the agent stays up, and the same agent runs the next
#    job correctly.
# 3. A submit flood (raw PUTs from many parallel clients) against a flamed with small
#    admission bounds is answered with fast 429s while long jobs keep running.
# Oracle: running jobs finished correctly through the flood (SUCCEEDED, output verified by
# the audit); a rejected submit left no jobs row and no spec.json; admitted submits never
# exceeded burst + rate x elapsed; every refusal was quick and carried Retry-After; agents
# were never fenced by the flood (agent routes are not limited).
# Every agent runs Firecracker under the jailer (DEMO_JAILER, default
# /opt/lab-firecracker/bin/jailer; set it empty to run unjailed): while a long job runs,
# its VMM is checked to run as the jail uid with no capabilities, NoNewPrivs and seccomp
# mode 2, inside its own mount namespace. Prints VERDICT: PASS / FAIL.
set -u
. "$(dirname "$0")/lib-demo.sh"
cd "$REPO"
demo_init demo-s8
export FLAME_MAX_SUBMITS=4 FLAME_MAX_CLIENT=32 FLAME_SUBMIT_RATE=20 FLAME_SUBMIT_BURST=20
FAIL=0
T0=$(date +%s)
note() { printf '  [%4ss] %s\n' $(( $(date +%s) - T0 )) "$*"; }
ok() { echo "  PASS $*"; }
no() { echo "  FAIL $*"; FAIL=1; }
sql() { psql "$FLAME_PG_URL" -qAt -F' ' -c "set search_path=$RUNID; $1" 2>&1 | grep -v '^SET$'; }
sub() { $FLAME job submit "$@" 2>&1 >/dev/null | sed -n 's/^job_id //p' | head -1; }
state() { sql "select state from jobs where job_id='$1'"; }
sr() { # job state/reason and the attempts' states/reasons
  echo "$(sql "select state || '/' || coalesce(reason, '') from jobs where job_id='$1'") (attempts: $(sql "select string_agg(state || '/' || coalesce(reason, ''), ',') from attempts where job_id='$1'"))"
}
wait_done() { # JOB [tenths]
  for _ in $(seq 1 "${2:-900}"); do case $(state "$1") in SUCCEEDED*|FAILED*|TIMED_OUT*|CANCELLED*) return 0;; esac; sleep 0.1; done; return 1
}
MNT=$W/state/a3
JAILER=${DEMO_JAILER-/opt/lab-firecracker/bin/jailer}
JAIL=(); [ -n "$JAILER" ] && JAIL=(--jailer "$JAILER")
cleanup8() {
  for f in "$W"/pids/*; do [ -e "$f" ] && stop_proc "$(basename "$f")"; done
  mountpoint -q "$MNT" 2>/dev/null && umount "$MNT"
  demo_cleanup
}
trap cleanup8 EXIT
echo "== demo-s8: hardening (schema/prefix $RUNID)"
docker compose up -d --wait >/dev/null 2>&1 || { no "compose up"; verdict 1; exit 1; }
bin/flamed migrate >/dev/null && start_flamed || { verdict 1; exit 1; }
grep -o '"msg":"admission".*' "$W/logs/flamed.log" | head -1 | sed 's/^/  flamed: /'
$FLAME image push demo:v1 images/out/x86_64 >/dev/null || { verdict 1; exit 1; }

echo "-- 1. disk filled to the reserve"
mkdir -p "$MNT" && mount -t tmpfs -o size=640m flame-s8 "$MNT" || { no "mount tmpfs"; verdict 1; exit 1; }
RES=128
start_agent a3 "${JAIL[@]}" --vcpus 1 --mem-mib 512 --disk-reserve-mib $RES --cache-mib 192
for _ in $(seq 1 100); do grep -q '"registered"' "$W/logs/a3.log" && break; sleep 0.1; done
avail() { df -B1M --output=avail "$MNT" | tail -1 | tr -d ' '; }
FILL=$(( $(avail) - RES - 8 ))
dd if=/dev/zero of="$MNT/fill" bs=1M count=$FILL status=none
note "filled $FILL MiB: $(avail) MiB free, reserve $RES MiB"
J=$(sub --image demo:v1 -- sh -c 'echo disk-ok > out/d')
sleep 8
s=$(state "$J"); g=$(sql "select count(*) from attempts where job_id='$J'")
[ "$s" = PENDING ] && [ "$g" = 0 ] && ok "no work offered to the full node (job $s, $g attempts, 8 s)" || no "full node: job $s with $g attempts"
rm -f "$MNT/fill"
note "space back: $(avail) MiB free"
wait_done "$J" 300 && [ "$(state "$J")" = SUCCEEDED ] && ok "the node took the job once space came back" || no "after freeing: $(state "$J")"

echo "-- 2. memory exhaustion and fork bomb, contained"
M=$(sub --image demo:v1 --mem-mib 128 --scratch-mib 16 --output-mib 8 --max-attempts 1 -- sh -c 'a=xxxxxxxx; while true; do a="$a$a"; done')
[ -n "$M" ] || no "memory bomb submit refused"
wait_done "$M" 600; s=$(sr "$M")
case $s in FAILED*guest_crashed*) ok "memory bomb contained: $s";; *) no "memory bomb: $s";; esac
F=$(sub --image demo:v1 --max-attempts 1 --timeout 15 -- sh -c 'f() { f | f & }; f; sleep 60')
wait_done "$F" 600; s=$(sr "$F")
case $s in FAILED*) ok "fork bomb contained: $s";; *) no "fork bomb: $s";; esac
alive a3 && ok "agent a3 still up" || no "agent a3 died"
cg=$(find /sys/fs/cgroup -maxdepth 4 -type d -name "agent-$RUNID-a3" 2>/dev/null | head -1)
if [ -n "$cg" ]; then
  n=$(find "$cg" -name cgroup.procs -exec cat {} + 2>/dev/null | wc -l)
  [ "$n" = 0 ] && ok "no attempt cgroup still holds a process" || no "$n processes left in attempt cgroups"
fi
A=$(sub --image demo:v1 -- sh -c 'echo after-bombs > out/a')
wait_done "$A" 300 && [ "$(state "$A")" = SUCCEEDED ] && ok "a3 ran the next job correctly" || no "next job: $(state "$A")"
stop_proc a3
umount "$MNT"

echo "-- 3. submit flood"
start_agent a1 "${JAIL[@]}" --vcpus 1 --mem-mib 512
start_agent a2 "${JAIL[@]}" --vcpus 1 --mem-mib 512
for i in 1 2 3 4; do sub --image demo:v1 -- sh -c "sleep 6; echo long-$i > out/l" >> "$W/long"; done
for _ in $(seq 1 300); do [ "$(sql "select count(*) from jobs where state='RUNNING'")" -ge 2 ] && break; sleep 0.1; done
note "$(sql "select count(*) from jobs where state='RUNNING'") long jobs running; flooding"
if [ -n "$JAILER" ]; then
  # A running VMM of a1: find it through a1's cgroup, then read its credentials.
  vm=""; for _ in $(seq 1 50); do
    for p in $(find "/sys/fs/cgroup/flamethrower/agent-$RUNID-a1" -name cgroup.procs -exec cat {} + 2>/dev/null); do
      [ "$(readlink /proc/$p/exe 2>/dev/null | xargs -r basename)" = firecracker ] && vm=$p
    done; [ -n "$vm" ] && break; sleep 0.1; done
  if [ -z "$vm" ]; then no "no running VMM found under a1's cgroup"; else
    st=/proc/$vm/status
    uid=$(awk '/^Uid:/ {print $2 "," $3 "," $4 "," $5}' $st); capeff=$(awk '/^CapEff:/ {print $2}' $st)
    nnp=$(awk '/^NoNewPrivs:/ {print $2}' $st); sec=$(awk '/^Seccomp:/ {print $2}' $st)
    mnt=$([ "$(readlink /proc/$vm/ns/mnt)" != "$(readlink /proc/self/ns/mnt)" ] && echo own || echo host)
    if [ "$uid" = 64000,64000,64000,64000 ] && [ "$capeff" = 0000000000000000 ] && [ "$nnp" = 1 ] && [ "$sec" = 2 ] && [ "$mnt" = own ]; then
      ok "jailed VMM pid $vm: uid $uid, CapEff $capeff, NoNewPrivs $nnp, Seccomp $sec, $mnt mount namespace"
    else no "VMM pid $vm not confined: uid $uid CapEff $capeff NoNewPrivs $nnp Seccomp $sec mnt $mnt"; fi
  fi
fi
N=400
for _ in $(seq 1 $N); do uuidgen | tr -d '-' ; done > "$W/flood-ids"
BODY='{"image":"demo:v1","command":["sh","-c","echo flood > out/f"]}'
F0=$(date +%s.%N)
xargs -P 48 -I{} curl -s -o /dev/null -D "$W/hdr-{}" -w '{} %{http_code} %{time_total}\n' -X PUT \
  -H "Authorization: Bearer $FLAME_API_TOKEN" -H 'Content-Type: application/json' -d "$BODY" \
  "$FLAME_URL/v1/jobs/{}" < "$W/flood-ids" > "$W/flood.txt"
F1=$(date +%s.%N)
EL=$(echo "$F1 - $F0" | bc)
acc=$(awk '$2==200' "$W/flood.txt" | wc -l); rej=$(awk '$2==429' "$W/flood.txt" | wc -l)
other=$(awk '$2!=200 && $2!=429' "$W/flood.txt" | wc -l)
note "$N submits in ${EL}s: $acc accepted, $rej refused with 429, $other other"
[ "$other" = 0 ] || no "$other submits answered neither 200 nor 429: $(awk '$2!=200 && $2!=429 {print $2}' "$W/flood.txt" | sort | uniq -c | tr '\n' ' ')"
[ "$rej" -gt 0 ] && ok "overload answered with 429 ($rej)" || no "no 429 under the flood"
bound=$(echo "$FLAME_SUBMIT_BURST + $FLAME_SUBMIT_RATE * $EL + 1" | bc | cut -d. -f1)
[ "$acc" -le "$bound" ] && ok "admitted $acc <= burst + rate x ${EL}s = $bound" || no "admitted $acc past the bound $bound"
slow=$(awk '$2==429 && $3 > 1.0' "$W/flood.txt" | wc -l)
p99=$(awk '$2==429 {print $3}' "$W/flood.txt" | sort -n | awk '{a[NR]=$1} END {print a[int(NR*0.99)+(NR*0.99>int(NR*0.99))]}')
[ "$slow" = 0 ] && ok "every refusal was fast (p99 ${p99}s, none over 1 s)" || no "$slow refusals took over 1 s"
noretry=0; for id in $(awk '$2==429 {print $1}' "$W/flood.txt"); do grep -qi '^retry-after:' "$W/hdr-$id" || noretry=$((noretry + 1)); done
[ "$noretry" = 0 ] && ok "every 429 carried Retry-After" || no "$noretry refusals without Retry-After"
awk '$2==429 {print $1}' "$W/flood.txt" | sort > "$W/rejected"
rows=$(sql "select job_id from jobs" | sort | comm -12 - "$W/rejected" | wc -l)
[ "$rows" = 0 ] && ok "no jobs row for any refused submit" || no "$rows refused submits have rows"
$FLAME debug bucket-ls jobs/ | grep '/spec.json$' | sed 's#.*jobs/\([0-9a-f]*\)/spec.json#\1#' | sort > "$W/specs"
specs=$(comm -12 "$W/specs" "$W/rejected" | wc -l)
[ "$specs" = 0 ] && ok "no spec.json for any refused submit" || no "$specs refused submits have spec.json"
for j in $(cat "$W/long"); do wait_done "$j" 600; done
n=0; for j in $(cat "$W/long"); do [ "$(state "$j")" = SUCCEEDED ] && n=$((n + 1)); done
[ "$n" = 4 ] && ok "the 4 long jobs running through the flood SUCCEEDED" || no "long jobs: $n/4 SUCCEEDED"
for a in a1 a2; do
  r=$(grep -c '"registered"' "$W/logs/$a.log")
  [ "$r" = 1 ] && ok "$a was never fenced during the flood" || no "$a registered $r times"
done
for _ in $(seq 1 1800); do [ "$(sql "select count(*) from jobs where state not in ('SUCCEEDED','FAILED','TIMED_OUT','CANCELLED')")" = 0 ] && break; sleep 0.1; done
note "all $(sql "select count(*) from jobs") jobs terminal"
$FLAME debug audit > "$W/audit.txt" && ok "audit: every job terminal, every winner verified" || { no "audit"; grep FAIL "$W/audit.txt" | head; }
verdict $FAIL
exit $FAIL
