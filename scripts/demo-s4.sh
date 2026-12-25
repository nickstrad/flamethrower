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
# Oracle: every job terminal with one result (`flame debug audit`); every grant (from
# job_events, one per attempt) went to a node that was ACTIVE when it was granted: a
# current session and not yet drained; each cancelled job's result is CANCELLED or the success that
# beat it, and the CLI printed the same; no VMM process left in any agent's cgroup, and no
# attempt directory or attempt cgroup on any node, including a1, left down (each attempt's
# guard removes them when its agent dies: SOL-1); the no-VM node was granted nothing; the
# copied-identity agent exited (node_busy) and did not loop; the agent reusing a4's node
# name exited 3 on the cgroup-root lock without sweeping a4's VMs (a4 still running);
# the drained a3 finished its
# drain on its own (no signal): it exited 0 by the drain deadline, its node is LEFT, and
# any attempt it still held was handed back (ABANDONED). The kill "during launch" must
# catch a LEASED attempt; a1's lost attempts must be rerun elsewhere; a2's and a4's old
# sessions must have ended superseded and expired. No VMM is looked for both in the agent
# cgroups and among the host's processes. After the 30 jobs, one more: a6 is drained while
# it runs a job longer than the drain deadline, so the attempt must be handed back
# (ABANDONED, uncharged) and the job must succeed on another node.
# Negative legs: a planted process, attempt dir and cgroup, and VMM are each seen by the
# checks that claim their absence; planted grants to a drained, a lost and a no-VM node are
# each counted; cancelling a job that already succeeded leaves it SUCCEEDED.
# Weaker than PLAN.md (docs/knowledge/demo-oracles.md): the upload "kill" is a crash point
# rather than a SIGKILL. Prints VERDICT: PASS / FAIL.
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
[ "${s:-}" = LEASED ] || bad "a1's attempt was ${s:-absent} at the kill, not LEASED: this is not a kill during launch"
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
[ "$(wc -l < "$W/jobs")" = 30 ] || bad "submitted $(wc -l < "$W/jobs") jobs, want 30"

echo "-- a2: dies mid-upload (crash point agent.before_outcome), restarted"
P2=$(pid_of a2)
for _ in $(seq 1 600); do kill -0 "$P2" 2>/dev/null || break; sleep 0.1; done
if kill -0 "$P2" 2>/dev/null; then bad "a2 never reached agent.before_outcome"; stop_proc a2
else wait "$P2"; rc=$?; rm -f "$W/pids/a2"; [ $rc = 86 ] && note "a2 exited mid-upload (status 86)" || bad "a2 exited $rc"; fi
start_agent a2 "${AF[@]}"

echo "-- a4 joins, and a5 with --allow-no-vm; a3 drained"
start_agent a4 "${AF[@]}"
# a5 joins here, while most of the queue is still pending: "granted nothing" means nothing
# unless there was work it could have been granted.
start_agent a5 --allow-no-vm "${AF[@]}"
for _ in $(seq 1 100); do grep -q '"registered"' "$W/logs/a5.log" && break; sleep 0.1; done
sleep 2
N3=$(node_of a3)
# The reply names the state the node was found in (PLAN.md D27): a3 is ACTIVE here.
DR=$($FLAME node drain "$N3" 2>&1) && DRAIN_AT=$(date -u +%FT%T.%NZ) && note "drain a3 → $DR" || bad "drain a3: $DR"
case "$DR" in "$N3 was ACTIVE: draining now"*) ;; *) bad "drain a3 did not say it found the node ACTIVE and started draining";; esac
# flamed's own clock at the drain: the deadline it set, less the 60 s grace.
D=$(sql "select drain_deadline - interval '60 seconds' from nodes where node_id='$N3'")
[ -n "$D" ] && DRAIN_AT=$D || note "drain_deadline already cleared; using the CLI's return time"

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

echo "-- hand-back: a6 is drained while it holds a job longer than the drain deadline"
# Only a6 (and later a7) has memory for this job, so the placement is not a matter of luck.
# It is a 31st job, after the churn's 30.
start_agent a6 --vcpus 1 --mem-mib 1024
sub handback $Q --mem-mib 768 -- sh -c 'sleep 75; echo back > out/h'; H=$JID
for _ in $(seq 1 300); do [ "$(sql "select state from attempts where job_id='$H'")" = RUNNING ] && break; sleep 0.2; done
N6=$(node_of a6)
[ "$(sql "select node_id from attempts where job_id='$H' and state='RUNNING'")" = "$N6" ] || bad "the hand-back job is not RUNNING on a6"
DR=$($FLAME node drain "$N6" 2>&1) && DRAIN6_AT=$(sql "select drain_deadline - interval '60 seconds' from nodes where node_id='$N6'") || bad "drain a6: $DR"
note "drain a6 with the job running → $DR"
case "$DR" in "$N6 was ACTIVE: draining now"*) ;; *) bad "drain a6 did not say it found the node ACTIVE and started draining";; esac
# Asked again, the drain is a no-op and says so (D27).
DR=$($FLAME node drain "$N6" 2>&1); note "drain a6 again → $DR"
case "$DR" in "$N6 is already DRAINING"*|"$N6 has already LEFT"*) ;; *) bad "a repeated drain of a6 did not say there was nothing to do";; esac
P6=$(pid_of a6)
for _ in $(seq 1 900); do kill -0 "$P6" 2>/dev/null || break; sleep 0.1; done
if kill -0 "$P6" 2>/dev/null; then bad "drained a6 still running"; stop_proc a6
else wait "$P6"; rc=$?; rm -f "$W/pids/a6"; [ $rc = 0 ] && note "a6 exited 0 at its drain deadline" || bad "drained a6 exited $rc"; fi
st=$(sql "select state from attempts where job_id='$H' and node_id='$N6'")
[ "$st" = ABANDONED ] && note "a6 handed the attempt back (ABANDONED)" || bad "a6's attempt is $st, want ABANDONED"
start_agent a7 --vcpus 1 --mem-mib 1024
for _ in $(seq 1 900); do case "$(sql "select state from jobs where job_id='$H'")" in SUCCEEDED|FAILED|CANCELLED) break;; esac; sleep 0.2; done
r=$(sql "select state, charged, dispatched from jobs where job_id='$H'")
[ "$r" = "SUCCEEDED 0 2" ] && note "the handed-back job reran on another node and SUCCEEDED, uncharged, two dispatches" || bad "the handed-back job is '$r', want 'SUCCEEDED 0 2'"

$FLAME node ls | sed 's/^/  /'
for a in a2 a4 a5 a7; do stop_proc "$a"; done   # TERM: drain and deregister; a1 stays down

echo "-- oracle"
N1=${N1:-$(node_of a1)}; N2=$(node_of a2); N4=$(node_of a4); N5=$(node_of a5)
n=$(sql "select count(*) from jobs where state not in ('SUCCEEDED','FAILED','CANCELLED')")
[ "$n" = 0 ] && echo "  PASS every job terminal" || { echo "  FAIL $n jobs not terminal"; FAIL=1; }
# "Every grant went to a node that was ACTIVE when it was granted (from job_events)": a
# current session then, and not after a3's drain (the only drain before the run ended).
GRANT_Q="select count(*) from job_events e where e.reason='granted' and (
  not exists (select 1 from sessions s where s.node_id=e.node_id and s.started_at <= e.at and (s.ended_at is null or e.at < s.ended_at))
  or (e.node_id='$N3' and e.at > '$DRAIN_AT') or (e.node_id='$N6' and e.at > '$DRAIN6_AT'))"
g=$(sql "select count(*) from job_events where reason='granted'"); na=$(sql "select count(*) from attempts")
[ "$g" -gt 0 ] && [ "$g" = "$na" ] && echo "  PASS job_events holds one grant per attempt ($g)" || { echo "  FAIL $g grant events for $na attempts"; FAIL=1; }
n=$(sql "$GRANT_Q")
[ "$n" = 0 ] && echo "  PASS every grant went to a node that was ACTIVE when it was granted" || { echo "  FAIL $n grants to a node that was not ACTIVE"; FAIL=1; }
# planted NODE QUERY: QUERY's answer with one extra grant to NODE, now, rolled back.
planted() {
  psql "$FLAME_PG_URL" -qAt <<SQL 2>&1 | grep -v '^SET$'
set search_path=$RUNID;
begin;
insert into job_events (job_id, node_id, at, actor, to_state, reason) values ('planted', '$1', now(), 'flamed', 'RUNNING', 'granted');
$2;
rollback;
SQL
}
for pair in "drained:$N3" "killed:$N1"; do
  [ "$(planted "${pair#*:}" "$GRANT_Q")" = 1 ] && neg_ok "a grant to the ${pair%:*} node now would be counted" || neg_bad "a planted grant to the ${pair%:*} node was not counted"
done
N5=$(node_of a5)
n=$(sql "select count(*) from nodes where node_id='$N5' and not ('firecracker' = any(capabilities))")
w=$(sql "select count(*) from job_events where reason='granted' and at > (select registered_at from nodes where node_id='$N5')")
[ "$n" = 1 ] && [ "$w" -gt 0 ] && echo "  PASS a5 registered without the firecracker capability, and $w grants were made after it joined" \
  || { echo "  FAIL a5 registration $n, grants after it $w: the next check would prove nothing"; FAIL=1; }
NOVM_Q="select count(*) from job_events where reason='granted' and node_id='$N5'"
n=$(sql "$NOVM_Q"); na=$(sql "select count(*) from attempts where node_id='$N5'")
[ "$n$na" = 00 ] && echo "  PASS the --allow-no-vm node was granted nothing" || { echo "  FAIL no-VM node got $n grants, $na attempts"; FAIL=1; }
[ "$(planted "$N5" "$NOVM_Q")" = 1 ] && neg_ok "a grant to the no-VM node would be counted" || neg_bad "a planted grant to the no-VM node was not counted"
while read -r j out; do
  st=$(sql "select state from jobs where job_id='$j'")
  case "$st" in CANCELLED|SUCCEEDED) ;; *) echo "  FAIL cancelled job $j is $st"; FAIL=1; continue;; esac
  echo "$out" | grep -q "$st" && echo "  PASS cancel $j: $st, and the CLI printed $st" || { echo "  FAIL cancel $j: row $st, CLI said: $out"; FAIL=1; }
done < "$W/cancels"
[ "$(wc -l < "$W/cancels")" = 3 ] || { echo "  FAIL $(wc -l < "$W/cancels") cancels recorded, want 3"; FAIL=1; }
DONEJ=$(awk '$2=="work-10"{print $1}' "$W/jobs")
out=$($FLAME job cancel "$DONEJ" 2>&1 | head -1); st=$(sql "select state from jobs where job_id='$DONEJ'")
[ "$st" = SUCCEEDED ] && grep -q SUCCEEDED <<<"$out" && neg_ok "cancelling a job that already succeeded changes nothing and the CLI says so: $out" \
  || neg_bad "cancel of a succeeded job: row $st, CLI: $out"
[ "$(sql "select state from jobs where job_id='$C_PEND'")" = CANCELLED ] || { echo "  FAIL the pending job was not CANCELLED"; FAIL=1; }
AGCG=/sys/fs/cgroup/flamethrower/agent-$RUNID
left=$(cg_procs "$AGCG-*")
[ "$left" = 0 ] && echo "  PASS no VMM process in any agent cgroup (a1, left down, included)" || { echo "  FAIL $left processes left"; FAIL=1; }
cg_canary "$AGCG-a1" "$AGCG-*"
h=$(vmm_under "$W" | tr '\n' ' ')
[ -z "$h" ] && echo "  PASS no firecracker process of this run on the host, in a cgroup or out of one" || { echo "  FAIL firecracker processes left: $h"; FAIL=1; }
vmm_canary "$W"
# leftovers AGENT: its attempt directories and attempt cgroups, as two counts.
leftovers() { echo "$(ls "$W/state/$1/attempts" 2>/dev/null | wc -l) $(ls -d "$AGCG-$1"/attempt-* 2>/dev/null | wc -l)"; }
# a1 is still down (never restarted, so no startup sweep ran): its attempts' guards are
# what removed its state. a1 must have had an attempt, or the check proves nothing.
[ -d "$W/state/a1/attempts" ] && [ "$(sql "select count(*) from attempts where node_id='$N1'")" -gt 0 ] \
  || { echo "  FAIL a1 has no attempts dir or no attempts: the left-down check would prove nothing"; FAIL=1; }
DIRS_OK=1
for a in a1 a2 a3 a4 a5 a6 a7; do
  read -r d c <<<"$(leftovers "$a")"
  [ "$d$c" = 00 ] || { echo "  FAIL $a left $d attempt dirs, $c cgroups"; FAIL=1; DIRS_OK=0; }
done
[ $DIRS_OK = 1 ] && echo "  PASS no attempt dirs or cgroups on any node, a1 (left down, never restarted) included"
had=0; [ -d "$AGCG-a2" ] && had=1
mkdir -p "$W/state/a2/attempts/canary" "$AGCG-a2/attempt-canary"
[ "$(leftovers a2)" = "1 1" ] && neg_ok "a planted attempt dir and cgroup on a2 are counted as left over" || neg_bad "planted leftovers on a2 counted as $(leftovers a2)"
rmdir "$W/state/a2/attempts/canary" "$AGCG-a2/attempt-canary"; [ $had = 1 ] || rmdir "$AGCG-a2"

# Slice 4's demonstrable behaviour, from the database.
n=$(sql "select count(*) from attempts where node_id='$N1' and state='LOST'")
bad1=$(sql "select count(*) from attempts a join jobs j using (job_id) where a.node_id='$N1' and a.state='LOST'
  and not (j.state='SUCCEEDED' and exists (select 1 from attempts w where w.attempt_id=j.winner and w.node_id<>'$N1'))")
[ "$n" -gt 0 ] && [ "$bad1" = 0 ] && echo "  PASS the killed node's $n lost attempts were rerun elsewhere and succeeded" || { echo "  FAIL a1: $n lost, $bad1 not rerun elsewhere"; FAIL=1; }
n=$(sql "select count(*) from sessions where node_id='$N2' and end_reason='superseded'")
[ "$n" -ge 1 ] && echo "  PASS the restarted a2 took its node over (old session superseded)" || { echo "  FAIL a2 has no superseded session"; FAIL=1; }
n=$(sql "select count(*) from sessions where node_id='$N4' and end_reason='expired'")
[ "$n" -ge 1 ] && echo "  PASS the frozen a4 was fenced (session expired) and rejoined" || { echo "  FAIL a4 has no expired session"; FAIL=1; }
n=$(sql "select count(*) from attempts where node_id='$N3' and state='LOST'")
[ "$n" = 0 ] && echo "  PASS no attempt of the drained a3 was lost" || { echo "  FAIL $n attempts of a3 LOST during a drain"; FAIL=1; }
echo "-- grants per node:"; sql "select n.name, count(a.*), string_agg(distinct a.state, ',') from nodes n left join attempts a using (node_id) group by n.name order by n.name" | sed 's/^/  /'
$FLAME debug audit || FAIL=1
note "elapsed"
verdict $FAIL
exit $FAIL
