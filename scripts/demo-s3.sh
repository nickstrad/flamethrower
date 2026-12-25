#!/usr/bin/env bash
# demo-s3.sh — slice 3 harness: the failure contract, one node (PLAN.md slice 3).
#
# One flamed and one flame-agent on vm-1. 20 job submissions including failures and a
# timeout, while: flamed exits at each named crash point in turn (FLAME_CRASH_AT) and is
# restarted; the agent exits at each of its crash points and is restarted; the agent is
# SIGKILLed by its recorded PID mid-run; the object store is stopped for ten seconds while
# heartbeats continue. Nothing is ever resubmitted: every convergence happens with no new
# user request.
# Oracle (`flame debug audit` plus SQL): every accepted job terminal with exactly one
# result; specs = accepted jobs = rows (20 submissions, 19 accepted); no job charged more
# than max_attempts; every winner verified as in slice 2 (output.tar also hashes to the
# fixture the job was written to produce); no ADMITTING or FINALIZING row; every named
# crash point in the source was reached; heartbeats were accepted while the store was
# down; the job whose flamed died before its spec was written is not accepted (no row, no
# spec, no result); no VMM left in the agent's cgroup. A client that could resend is
# killed with flamed, so only the reaper can converge the submit crash points.
# Negative legs: the leftover-process check sees a planted process; the audit fails on a
# row left ADMITTING or FINALIZING or charged past max_attempts; the max_dispatches query
# counts a tampered row. Prints VERDICT: PASS / FAIL.
set -u
. "$(dirname "$0")/lib-demo.sh"
cd "$REPO"
demo_init demo-s3
export FLAME_ADMIT_TIMEOUT=5s
FAIL=0
PENDING=
T0=$(date +%s)
note() { printf '  [%4ss] %s\n' $(( $(date +%s) - T0 )) "$*"; }
bad() { note "FAIL: $*"; FAIL=1; }
echo "== demo-s3: the failure contract, one node (schema/prefix $RUNID)"
docker compose up -d --wait >/dev/null 2>&1 || { echo "  FAIL compose up"; verdict 1; exit 1; }
bin/flamed migrate >/dev/null || { verdict 1; exit 1; }
start_flamed || { verdict 1; exit 1; }
AGENT_FLAGS=(--vcpus 2 --mem-mib 1024)
start_agent a1 "${AGENT_FLAGS[@]}"
$FLAME image push demo:v1 images/out/x86_64 >/dev/null || { bad "image push"; verdict 1; exit 1; }
CG=/sys/fs/cgroup/flamethrower/agent-$RUNID-a1
EXPECT=$W/expect; : > "$EXPECT"

# submit NAME EXPECT_STATE ARGS... → $JID (sent once, never repeated)
# WANT=<payload sha> submit ... adds the fixture digest to the expectations.
submit() {
  local name=$1 st=$2; shift 2
  $FLAME job submit "$@" >/dev/null 2>"$W/sub-$name.err"; local rc=$?
  JID=$(sed -n 's/^job_id //p' "$W/sub-$name.err" | head -1)
  [ -n "$JID" ] || { bad "submit $name printed no job_id"; return 1; }
  [ $rc = 0 ] || { bad "submit $name failed: $(tail -1 "$W/sub-$name.err")"; return 1; }
  [ "$st" != - ] && echo "$JID $st ${WANT:--}" >> "$EXPECT"
  note "submitted $name $JID (expect $st)"
}
# For a submit that dies with flamed: the client is killed too (it would otherwise resend
# the same request and be accepted through the submit path), so whatever happens to the job
# next is the reaper's doing. → $JID and $CLI
submit_orphan() { # NAME
  local name=$1; shift
  ( cd "$REPO" && exec $FLAME job submit "$@" ) >/dev/null 2>"$W/sub-$name.err" &
  CLI=$!
  for _ in $(seq 1 50); do JID=$(sed -n 's/^job_id //p' "$W/sub-$name.err" | head -1); [ -n "$JID" ] && break; sleep 0.1; done
  [ -n "$JID" ] || { bad "submit $name printed no job_id"; return 1; }
}
kill_client() {
  [ "$(readlink /proc/$CLI/cwd)" = "$REPO" ] && kill -KILL "$CLI" 2>/dev/null; wait "$CLI" 2>/dev/null
}
state_of() { psql "$FLAME_PG_URL" -qAt -c "select state from $RUNID.jobs where job_id='$1'" 2>/dev/null; }
wait_state() { # JID STATE... (up to 120 s)
  local j=$1; shift
  for _ in $(seq 1 600); do
    local s; s=$(state_of "$j")
    for want in "$@"; do [ "$s" = "$want" ] && return 0; done
    sleep 0.2
  done
  bad "job $j never reached $* (is $(state_of "$j"))"; return 1
}
# Run flamed armed at POINT; wait for it to exit with the crash-point status; restart it.
arm_flamed() { stop_proc flamed; FLAME_CRASH_AT=$1 start_flamed; }
await_crash() { # NAME POINT
  local p; p=$(pid_of "$1")
  for _ in $(seq 1 600); do kill -0 "$p" 2>/dev/null || break; sleep 0.2; done
  if kill -0 "$p" 2>/dev/null; then bad "$1 never reached $2"; stop_proc "$1"; return 1; fi
  wait "$p"; local rc=$?
  rm -f "$W/pids/$1"
  if [ $rc = 86 ]; then note "$1 exited at crash point $2 (status 86)"; echo "$2" >> "$W/points"
  else bad "$1 exited with $rc, not at $2"; fi
}
Q="--image demo:v1"

echo "-- flamed crash points"
arm_flamed submit.after_intent
# The reaper must drop the orphaned ADMITTING row, whose spec was never written.
submit_orphan never $Q -- true; NOJOB=$JID
note "submitted never-accepted $NOJOB (its client is killed with flamed)"
await_crash flamed submit.after_intent
kill_client
start_flamed
sleep 7   # past FLAME_ADMIT_TIMEOUT: the reaper sweeps the ADMITTING row
arm_flamed submit.after_spec
submit_orphan admitted-by-reaper $Q -- sh -c 'echo late > out/x'; ADMJ=$JID
echo "$ADMJ SUCCEEDED $(tree_sha x late)" >> "$EXPECT"
note "submitted admitted-by-reaper $ADMJ (expect SUCCEEDED; its client is killed with flamed)"
await_crash flamed submit.after_spec; kill_client; start_flamed
wait_state "$ADMJ" SUCCEEDED
for p in decide.after_intent decide.after_result; do
  arm_flamed $p
  WANT=$(tree_sha p "$p") submit "$p" SUCCEEDED $Q -- sh -c "echo $p > out/p"
  await_crash flamed $p; start_flamed
  wait_state "$JID" SUCCEEDED
done
arm_flamed complete.after_charge
submit fail-charged FAILED $Q --max-attempts 2 -- sh -c 'exit 5'
await_crash flamed complete.after_charge; start_flamed
wait_state "$JID" FAILED
arm_flamed loss.before_charge
WANT=$(tree_sha ok ok) submit lost-mid-run SUCCEEDED $Q -- sh -c 'sleep 15; echo ok > out/ok'; LOSTJ=$JID
wait_state "$LOSTJ" RUNNING && sleep 2
VMM=$(cat "$CG"/attempt-*/cgroup.procs 2>/dev/null | head -1)
[ -n "$VMM" ] || bad "no VMM found in a1's cgroup while the attempt ran: the mid-run kill would prove nothing"
note "SIGKILL agent a1 (pid $(pid_of a1)) mid-run; VMM pid ${VMM:-?}"
stop_proc a1 KILL
sleep 1
if [ -n "$VMM" ] && kill -0 "$VMM" 2>/dev/null; then bad "VMM $VMM survived its agent"; elif [ -n "$VMM" ]; then note "VMM $VMM gone with its agent"; fi
await_crash flamed loss.before_charge; start_flamed
start_agent a1 "${AGENT_FLAGS[@]}"
wait_state "$LOSTJ" SUCCEEDED
# An agent crash charges every attempt it holds (PLAN.md D10), so each crash below runs
# with only its own job on the node, and the next starts once that job is decided.

echo "-- agent crash points"
for p in agent.before_upload agent.before_outcome agent.before_complete; do
  stop_proc a1; FLAME_CRASH_AT=$p start_agent a1 "${AGENT_FLAGS[@]}"
  WANT=$(tree_sha p "$p") submit "$p" SUCCEEDED $Q -- sh -c "echo $p > out/p"
  await_crash a1 $p
  start_agent a1 "${AGENT_FLAGS[@]}"
  wait_state "$JID" SUCCEEDED
done

# Crash points around the session file, which is written before Register (PLAN.md
# section 13.1) and names the new session and the one live before it.
# agent.after_session_file: flamed still holds the previous session; agent.after_register:
# flamed holds the new one. Either way the restarted agent supersedes the live session at
# once: it must register within 5 s, half the 10 s session TTL it used to wait out.
for p in agent.after_register agent.after_session_file; do
  stop_proc a1; FLAME_CRASH_AT=$p start_agent a1 "${AGENT_FLAGS[@]}"
  await_crash a1 $p
  # The log is appended across restarts: the restart must add a registration.
  before=$(grep -c '"registered"' "$W/logs/a1.log")
  start_agent a1 "${AGENT_FLAGS[@]}"
  ok=0
  for _ in $(seq 1 25); do [ "$(grep -c '"registered"' "$W/logs/a1.log")" -gt "$before" ] && alive a1 && { ok=1; break; }; sleep 0.2; done
  [ $ok = 1 ] && note "a1 registered again within 5 s after crashing at $p" || bad "a1 did not register again within 5 s after crashing at $p"
done

echo "-- object store stopped for 10 s while jobs run and heartbeats continue"
S3J=()
for i in 1 2 3 4; do WANT=$(tree_sha i "$i") submit "s3-outage-$i" SUCCEEDED $Q -- sh -c "sleep 3; echo $i > out/i"; S3J+=("$JID"); done
sleep 2
if [ -n "${DEMO_SKIP_S3_STOP:-}" ]; then
  PENDING="s3-outage"; note "PENDING: object-store outage skipped (DEMO_SKIP_S3_STOP)"
else
  NODE=$(cat "$W/state/a1/node_id")
  beat_at() { psql "$FLAME_PG_URL" -qAt -c "select extract(epoch from last_heartbeat_at)::bigint from $RUNID.nodes where node_id='$NODE'"; }
  REG=$(grep -c '"registered"' "$W/logs/a1.log")
  docker compose stop seaweedfs >/dev/null 2>&1 && note "seaweedfs stopped"
  [ "$(curl -s -o /dev/null -w '%{http_code}' --max-time 3 "$FLAME_S3_ENDPOINT/")" = 000 ] || bad "the object store still answers after the stop"
  B0=$(beat_at)
  sleep 10
  B1=$(beat_at)
  [ $(( B1 - B0 )) -ge 7 ] && note "heartbeats were accepted while the store was down (last_heartbeat_at advanced $(( B1 - B0 )) s)" \
    || bad "heartbeats did not continue: last_heartbeat_at advanced $(( B1 - B0 )) s in 10 s"
  [ "$(grep -c '"registered"' "$W/logs/a1.log")" = "$REG" ] || bad "a1 was fenced during the outage (registered again)"
  docker compose start seaweedfs >/dev/null 2>&1 && note "seaweedfs started"
  docker compose up -d --wait seaweedfs >/dev/null 2>&1
  for _ in $(seq 1 100); do [ "$(curl -s -o /dev/null -w '%{http_code}' "$FLAME_S3_ENDPOINT/")" != 000 ] && break; sleep 0.2; done
  note "object store answering again"
fi
alive a1 && note "agent a1 still alive (heartbeats did not need the store)" || bad "agent a1 died during the outage"

echo "-- the rest: a timeout, failures, successes"
submit timeout  FAILED    $Q --timeout 3 --max-attempts 1 -- sleep 60
submit fail-1   FAILED    $Q --max-attempts 2 -- sh -c 'echo no; exit 1'
submit fail-2   FAILED    $Q --max-attempts 1 -- false
for i in 1 2 3 4; do WANT=$(tree_sha i "$i") submit "ok-$i" SUCCEEDED $Q -- sh -c "echo $i > out/i"; done

echo "-- waiting for every accepted job to be terminal (no new requests)"
while read -r j st _; do wait_state "$j" SUCCEEDED FAILED CANCELLED; done < "$EXPECT"
sleep 2
echo "-- jobs:"
psql "$FLAME_PG_URL" -qAt -F' ' -c "select job_id, state, reason, 'charged='||charged||'/'||max_attempts, 'dispatched='||dispatched, 'exec='||executions from $RUNID.jobs order by accepted_at" | sed 's/^/  /'
echo "-- oracle:"
n=$(psql "$FLAME_PG_URL" -qAt -c "select count(*) from $RUNID.jobs where job_id='$NOJOB'")
[ "$n" = 0 ] && echo "  PASS $NOJOB (submit died before its spec) was not accepted" || { echo "  FAIL $NOJOB has a row"; FAIL=1; }
BUCKET=$($FLAME debug bucket-ls jobs/)
grep -q "jobs/$NOJOB/" <<<"$BUCKET" && { echo "  FAIL the never-accepted job left objects in the bucket"; FAIL=1; } \
  || echo "  PASS $NOJOB left no spec.json or result.json in the bucket"
grep -q "jobs/$ADMJ/spec.json" <<<"$BUCKET" && neg_ok "the same listing does find the accepted job $ADMJ" \
  || neg_bad "the bucket listing does not show an accepted job, so the absence above proves nothing"
rows=$(psql "$FLAME_PG_URL" -qAt -c "select count(*) from $RUNID.jobs"); specs=$(grep -c '/spec.json$' <<<"$BUCKET")
acc=$(wc -l < "$EXPECT"); results=$(grep -c '/result.json$' <<<"$BUCKET")
[ "$rows" = "$acc" ] && [ "$specs" = "$acc" ] && [ "$results" = "$acc" ] && echo "  PASS specs = rows = results = accepted jobs ($acc)" \
  || { echo "  FAIL specs $specs, rows $rows, results $results, accepted $acc"; FAIL=1; }
[ $(( acc + 1 )) = 20 ] && echo "  PASS 20 jobs were submitted" || { echo "  FAIL $(( acc + 1 )) submissions, want 20"; FAIL=1; }
over_dispatch() { psql "$FLAME_PG_URL" -qAt -c "select count(*) from $RUNID.jobs where dispatched > max_dispatches"; }
n=$(over_dispatch)
[ "$n" = 0 ] && echo "  PASS no job dispatched past max_dispatches" || { echo "  FAIL $n jobs over max_dispatches"; FAIL=1; }
# Every crash point the source names was reached by this run.
points_in_source() { grep -rhoE --exclude='*_test.go' 'crash\("[a-z_.]+"\)' internal | sed 's/.*("//; s/").*//' | sort -u; }
reached() { diff <(points_in_source) <(sort -u "$1") >/dev/null; }
reached "$W/points" && echo "  PASS every named crash point was reached ($(points_in_source | wc -l): $(points_in_source | tr '\n' ' '))" \
  || { echo "  FAIL crash points differ: $(diff <(points_in_source) <(sort -u "$W/points") | grep '^[<>]' | tr '\n' ' ')"; FAIL=1; }
grep -v loss.before_charge "$W/points" > "$W/points-short"
reached "$W/points-short" && neg_bad "a run that skipped loss.before_charge was accepted" || neg_ok "a run that skipped a crash point is not accepted"
left=$(cat "$CG"/attempt-*/cgroup.procs 2>/dev/null | wc -l)
[ "$left" = 0 ] && echo "  PASS no VMM left in $CG" || { echo "  FAIL $left processes left in $CG"; FAIL=1; }
cg_canary "$CG" "$CG"
$FLAME debug audit --expect "$EXPECT" || FAIL=1
echo "-- negative legs: rows the oracle must reject (flamed stopped, so the reaper does not repair them)"
stop_proc a1; stop_proc flamed
F1=$(awk '$2=="FAILED"{print $1; exit}' "$EXPECT")
tamper_audit "a row left ADMITTING" "$ADMJ" state "'ADMITTING'" "left in ADMITTING"
tamper_audit "a row left FINALIZING" "$ADMJ" state "'FINALIZING'" "left in FINALIZING"
tamper_audit "a job charged past max_attempts" "$F1" charged "max_attempts + 1" "charged [0-9]+ > max_attempts"
old=$(psql "$FLAME_PG_URL" -qAt -c "select dispatched from $RUNID.jobs where job_id='$F1'")
psql "$FLAME_PG_URL" -qc "update $RUNID.jobs set dispatched = max_dispatches + 1 where job_id='$F1'"
[ "$(over_dispatch)" = 1 ] && neg_ok "a job dispatched past max_dispatches is counted" || neg_bad "the max_dispatches query missed a tampered row"
psql "$FLAME_PG_URL" -qc "update $RUNID.jobs set dispatched = $old where job_id='$F1'"
echo "  submissions: $(( $(wc -l < "$EXPECT") + 1 )) ($(wc -l < "$EXPECT") accepted), elapsed $(( $(date +%s) - T0 ))s"
if [ $FAIL = 0 ] && [ -n "${PENDING:-}" ]; then echo "VERDICT: PENDING ($PENDING)"; exit 0; fi
verdict $FAIL
exit $FAIL
