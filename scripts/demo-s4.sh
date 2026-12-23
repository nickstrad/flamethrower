#!/usr/bin/env bash
# demo-s4.sh — slice 4 harness, the churn demo: nodes join and leave; cancel (PLAN.md slice 4).
#
# Three agents on vm-1 and 30 jobs. While they run: a1 is SIGKILLed by its recorded PID
# during a launch and LEFT DOWN; a2 dies mid-upload (crash point agent.before_outcome:
# output uploaded, outcome not) and is restarted; a fourth agent joins; a3 is drained; a4
# is frozen with SIGSTOP past the session TTL and resumed (fenced, rejoins); a stale copy
# of a4's state directory is started as a second agent on that identity (under its own
# node name), and a second agent with a4's node name (its own state directory) is started
# beside a4; three jobs are
# cancelled (one pending, one running, one just as it finishes); an agent started with
# --allow-no-vm joins without the firecracker capability.
# Oracle: every job terminal with one result (`flame debug audit`); every grant went to a
# session that was current, of a node not yet drained, when it was granted (SQL over
# attempts and sessions); each cancelled job's result is CANCELLED or the success that
# beat it, and the CLI printed the same; no VMM process left in any agent's cgroup, and no
# attempt directory on any live node (the node left down keeps its directories until its
# next start sweeps them; its VMMs must be gone); the no-VM node was granted nothing; the
# copied-identity agent exited (node_busy) and did not loop; the agent reusing a4's node
# name exited 3 on the cgroup-root lock without sweeping a4's VMs (a4 still running);
# the drained a3 finished its
# drain on its own (no signal): it exited 0 by the drain deadline, its node is LEFT, and
# any attempt it still held was handed back (ABANDONED). Prints VERDICT: PASS / FAIL.
set -u
. "$(dirname "$0")/lib-demo.sh"
cd "$REPO"
demo_init demo-s4
FAIL=0
T0=$(date +%s)
note() { printf '  [%4ss] %s\n' $(( $(date +%s) - T0 )) "$*"; }
bad() { note "FAIL: $*"; FAIL=1; }
sql() { psql "$FLAME_PG_URL" -qAt -F' ' -c "set search_path=$RUNID; $1" 2>&1 | grep -v '^SET$'; }
node_of() { cat "$W/state/$1/node_id" 2>/dev/null; }
echo "== demo-s4: churn — nodes join and leave; cancel (schema/prefix $RUNID)"
docker compose up -d --wait >/dev/null 2>&1 || { echo "  FAIL compose up"; verdict 1; exit 1; }
bin/flamed migrate >/dev/null || { verdict 1; exit 1; }
start_flamed || { verdict 1; exit 1; }
AF=(--vcpus 1 --mem-mib 512)
start_agent a1 "${AF[@]}"
FLAME_CRASH_AT=agent.before_outcome start_agent a2 "${AF[@]}"
start_agent a3 "${AF[@]}"
$FLAME image push demo:v1 images/out/x86_64 >/dev/null || { bad "image push"; verdict 1; exit 1; }
sleep 1
EXPECT=$W/expect; : > "$EXPECT"
Q="--image demo:v1"
sub() { # NAME ARGS... → $JID
  local name=$1; shift
  JID=$($FLAME job submit "$@" 2>&1 >/dev/null | sed -n 's/^job_id //p' | head -1)
  [ -n "$JID" ] || { bad "submit $name"; return 1; }
  echo "$JID $name" >> "$W/jobs"
}

echo "-- 30 jobs; a1 SIGKILLed during a launch and left down"
N1=$(node_of a1)
for i in 1 2 3; do sub "work-$i" $Q -- sh -c "sleep $(( 2 + i % 4 )); echo $i > out/i"; done
# The first grant on a node stages the kernel and rootfs (~110 MB) into its cache, so the
# attempt sits in LEASED long enough to catch it there.
for _ in $(seq 1 400); do
  s=$(sql "select state from attempts where node_id='$N1' and state in ('LEASED','RUNNING') order by (state='LEASED') desc limit 1")
  [ -n "$s" ] && break; sleep 0.02
done
VMMS1=$(cat /sys/fs/cgroup/flamethrower/agent-$RUNID-a1/attempt-*/cgroup.procs 2>/dev/null | tr '\n' ' ')
note "a1 holds an attempt in ${s:-?}; SIGKILL pid $(pid_of a1) (VMM pids: ${VMMS1:-none yet})"
stop_proc a1 KILL
sleep 1
for v in $VMMS1; do kill -0 "$v" 2>/dev/null && bad "VMM $v of a1 survived"; done
for i in $(seq 4 26); do sub "work-$i" $Q -- sh -c "sleep $(( 2 + i % 4 )); echo $i > out/i"; done
sub cancel-pending $Q --mem-mib 2048 -- true;          C_PEND=$JID   # larger than any node: stays PENDING
sub cancel-running $Q -- sleep 120;                    C_RUN=$JID
sub cancel-finishing $Q -- sh -c 'sleep 3; echo done > out/d'; C_FIN=$JID
sub tail-1 $Q -- sh -c 'echo tail > out/t'
note "submitted $(wc -l < "$W/jobs") jobs"

echo "-- a2: dies mid-upload (crash point agent.before_outcome), restarted"
P2=$(pid_of a2)
for _ in $(seq 1 600); do kill -0 "$P2" 2>/dev/null || break; sleep 0.1; done
if kill -0 "$P2" 2>/dev/null; then bad "a2 never reached agent.before_outcome"; stop_proc a2
else wait "$P2"; rc=$?; rm -f "$W/pids/a2"; [ $rc = 86 ] && note "a2 exited mid-upload (status 86)" || bad "a2 exited $rc"; fi
start_agent a2 "${AF[@]}"

echo "-- a4 joins; a3 drained"
start_agent a4 "${AF[@]}"
sleep 2
N3=$(node_of a3)
$FLAME node drain "$N3" >/dev/null && DRAIN_AT=$(date -u +%FT%T.%NZ) && note "drained a3 ($N3)" || bad "drain a3"

echo "-- cancels"
for _ in $(seq 1 300); do [ "$(sql "select state from jobs where job_id='$C_RUN'")" = RUNNING ] && break; sleep 0.2; done
for j in "$C_PEND" "$C_RUN"; do
  out=$($FLAME job cancel "$j" 2>&1 | head -1); echo "$j $out" >> "$W/cancels"; note "cancel $j → $out"
done
for _ in $(seq 1 300); do [ "$(sql "select state from jobs where job_id='$C_FIN'")" = RUNNING ] && break; sleep 0.2; done
sleep 2.6
out=$($FLAME job cancel "$C_FIN" 2>&1 | head -1); echo "$C_FIN $out" >> "$W/cancels"; note "cancel (finishing) $C_FIN → $out"

echo "-- a4: a stale copy of its state directory, then frozen past the TTL and resumed"
for _ in $(seq 1 50); do [ -s "$W/state/a4/session_id" ] && break; sleep 0.1; done
mkdir -p "$W/state"; cp -a "$W/state/a4" "$W/state/a4copy"; rm -f "$W/state/a4copy/lock" 2>/dev/null
P4=$(pid_of a4); kill -STOP "$P4"; note "SIGSTOP a4 (pid $P4) for 14 s"
sleep 14
kill -CONT "$P4"; note "SIGCONT a4"
for _ in $(seq 1 100); do [ "$(grep -c '"registered"' "$W/logs/a4.log")" -ge 2 ] && break; sleep 0.1; done
[ "$(grep -c '"registered"' "$W/logs/a4.log")" -ge 2 ] && note "a4 was fenced and registered a new session" || bad "a4 did not rejoin"
# Its own node name (so its own cgroup root): it gets as far as registering, as the copy
# of an identity would on another host, and must be refused node_busy.
start_proc a4copy "$REPO/bin/flame-agent" --state-dir "$W/state/a4copy" --name "$RUNID-a4copy" "${AF[@]}"
PC=$(pid_of a4copy)
for _ in $(seq 1 100); do kill -0 "$PC" 2>/dev/null || break; sleep 0.1; done
if kill -0 "$PC" 2>/dev/null; then bad "copied-identity agent still running"; stop_proc a4copy
else wait "$PC"; rc=$?; rm -f "$W/pids/a4copy"; note "copied-identity agent exited with status $rc: $(grep -o 'node busy[^"]*' "$W/logs/a4copy.log" | head -1)"
  [ $rc = 3 ] || bad "copy exited $rc, want 3"
  grep -q 'node busy' "$W/logs/a4copy.log" || bad "copy was not refused node_busy"
  [ "$(grep -c 'flame-agent starting' "$W/logs/a4copy.log")" = 1 ] || bad "copy looped"
fi
# a4's node name with a fresh state directory: the cgroup root is a4's, so it must stop
# before its startup sweep would kill a4's VMs.
start_proc a4same "$REPO/bin/flame-agent" --state-dir "$W/state/a4same" --name "$RUNID-a4" "${AF[@]}"
PS=$(pid_of a4same)
for _ in $(seq 1 100); do kill -0 "$PS" 2>/dev/null || break; sleep 0.1; done
if kill -0 "$PS" 2>/dev/null; then bad "second agent on a4's node name still running"; stop_proc a4same
else wait "$PS"; rc=$?; rm -f "$W/pids/a4same"
  note "agent reusing a4's node name exited with status $rc: $(grep -o 'cgroup root is in use[^:]*' "$W/logs/a4same.log" | head -1)"
  [ $rc = 3 ] && grep -q 'cgroup root is in use' "$W/logs/a4same.log" || bad "agent reusing a4's node name: status $rc, not refused on the cgroup root"
  grep -q 'killed leftover attempts' "$W/logs/a4same.log" && bad "agent reusing a4's node name swept a cgroup"
fi
alive a4 || bad "a4 died beside the agents reusing its identity or name"

echo "-- a5 joins with --allow-no-vm"
start_agent a5 --allow-no-vm "${AF[@]}"

echo "-- waiting for every job to be terminal"
while read -r j n; do
  for _ in $(seq 1 900); do case "$(sql "select state from jobs where job_id='$j'")" in SUCCEEDED|FAILED|CANCELLED|"") break;; esac; sleep 0.2; done
done < "$W/jobs"
note "all terminal"

echo "-- a3 finishes its drain without a signal"
P3=$(pid_of a3)
# The drain deadline is 60 s after the drain call (DrainGrace); allow the claim long-poll
# and a heartbeat on top.
for _ in $(seq 1 900); do kill -0 "$P3" 2>/dev/null || break; sleep 0.1; done
if kill -0 "$P3" 2>/dev/null; then bad "drained a3 (pid $P3) still running $(( $(date +%s) - T0 ))s in: the drain never finished"; stop_proc a3
else wait "$P3"; rc=$?; rm -f "$W/pids/a3"
  [ $rc = 0 ] && note "a3 exited 0 on its own after the drain" || bad "drained a3 exited $rc"
fi
st=$(sql "select state from nodes where node_id='$N3'")
[ "$st" = LEFT ] && note "a3's node is LEFT" || bad "a3's node is $st, want LEFT"
n=$(sql "select count(*) from attempts where node_id='$N3' and state in ('LEASED','RUNNING')")
[ "$n" = 0 ] || bad "a3 left $n attempts live"

$FLAME node ls | sed 's/^/  /'
for a in a2 a4 a5; do stop_proc "$a"; done   # TERM: drain and deregister; a1 stays down

echo "-- oracle"
n=$(sql "select count(*) from jobs where state not in ('SUCCEEDED','FAILED','CANCELLED')")
[ "$n" = 0 ] && echo "  PASS every job terminal" || { echo "  FAIL $n jobs not terminal"; FAIL=1; }
n=$(sql "select count(*) from attempts a join sessions s using (session_id) where s.ended_at is not null and a.granted_at >= s.ended_at")
[ "$n" = 0 ] && echo "  PASS every grant went to a session current at grant time" || { echo "  FAIL $n grants after their session ended"; FAIL=1; }
n=$(sql "select count(*) from attempts where node_id='$N3' and granted_at > '$DRAIN_AT'")
[ "$n" = 0 ] && echo "  PASS no grant to a3 after its drain was acknowledged" || { echo "  FAIL $n grants to drained a3"; FAIL=1; }
N5=$(node_of a5)
n=$(sql "select count(*) from attempts where node_id='$N5'")
[ "$n" = 0 ] && echo "  PASS the --allow-no-vm node was granted nothing" || { echo "  FAIL no-VM node got $n grants"; FAIL=1; }
while read -r j out; do
  st=$(sql "select state from jobs where job_id='$j'")
  case "$st" in CANCELLED|SUCCEEDED) ;; *) echo "  FAIL cancelled job $j is $st"; FAIL=1; continue;; esac
  echo "$out" | grep -q "$st" && echo "  PASS cancel $j: $st, and the CLI printed $st" || { echo "  FAIL cancel $j: row $st, CLI said: $out"; FAIL=1; }
done < "$W/cancels"
[ "$(sql "select state from jobs where job_id='$C_PEND'")" = CANCELLED ] || { echo "  FAIL the pending job was not CANCELLED"; FAIL=1; }
left=$(cat /sys/fs/cgroup/flamethrower/agent-$RUNID-*/attempt-*/cgroup.procs 2>/dev/null | wc -l)
[ "$left" = 0 ] && echo "  PASS no VMM process in any agent cgroup (a1, left down, included)" || { echo "  FAIL $left processes left"; FAIL=1; }
DIRS_OK=1
for a in a2 a3 a4 a5; do
  d=$(ls "$W/state/$a/attempts" 2>/dev/null | wc -l); c=$(ls -d /sys/fs/cgroup/flamethrower/agent-$RUNID-$a/attempt-* 2>/dev/null | wc -l)
  [ "$d$c" = 00 ] || { echo "  FAIL $a left $d attempt dirs, $c cgroups"; FAIL=1; DIRS_OK=0; }
done
[ $DIRS_OK = 1 ] && echo "  PASS no attempt dirs or cgroups on the nodes that stopped cleanly; a1 (left down) holds $(ls "$W/state/a1/attempts" 2>/dev/null | wc -l) dirs for its next start to sweep"
echo "-- grants per node:"; sql "select n.name, count(a.*), string_agg(distinct a.state, ',') from nodes n left join attempts a using (node_id) group by n.name order by n.name" | sed 's/^/  /'
$FLAME debug audit || FAIL=1
note "elapsed"
verdict $FAIL
exit $FAIL
