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
# result; specs = accepted jobs; no job charged more than max_attempts; every winner
# verified as in slice 2; no ADMITTING or FINALIZING row; the job whose flamed died before
# its spec was written is not accepted; no VMM left in the agent's cgroup.
# Prints VERDICT: PASS / FAIL.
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
submit() {
  local name=$1 st=$2; shift 2
  $FLAME job submit "$@" >/dev/null 2>"$W/sub-$name.err"; local rc=$?
  JID=$(sed -n 's/^job_id //p' "$W/sub-$name.err" | head -1)
  [ -n "$JID" ] || { bad "submit $name printed no job_id"; return 1; }
  [ $rc = 0 ] || { bad "submit $name failed: $(tail -1 "$W/sub-$name.err")"; return 1; }
  [ "$st" != - ] && echo "$JID $st" >> "$EXPECT"
  note "submitted $name $JID (expect $st)"
}
submit_bg() { # like submit, but the CLI call may hang on a dying flamed: run it detached
  local name=$1 st=$2; shift 2
  ( $FLAME job submit "$@" >/dev/null 2>"$W/sub-$name.err" ) &
  for _ in $(seq 1 50); do JID=$(sed -n 's/^job_id //p' "$W/sub-$name.err" | head -1); [ -n "$JID" ] && break; sleep 0.1; done
  [ -n "$JID" ] || { bad "submit $name printed no job_id"; return 1; }
  [ "$st" != - ] && echo "$JID $st" >> "$EXPECT"
  note "submitted $name $JID (expect $st)"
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
  [ $rc = 86 ] && note "$1 exited at crash point $2 (status 86)" || bad "$1 exited with $rc, not at $2"
}
Q="--image demo:v1"

echo "-- flamed crash points"
arm_flamed submit.after_intent
# The client dies with flamed here (it would otherwise resend the same request and be
# accepted): the reaper must drop the orphaned ADMITTING row, whose spec was never written.
( cd "$REPO" && exec $FLAME job submit $Q -- true ) >/dev/null 2>"$W/sub-never.err" &
CLI=$!
for _ in $(seq 1 50); do NOJOB=$(sed -n 's/^job_id //p' "$W/sub-never.err" | head -1); [ -n "$NOJOB" ] && break; sleep 0.1; done
note "submitted never-accepted $NOJOB (its client is killed with flamed)"
await_crash flamed submit.after_intent
[ "$(readlink /proc/$CLI/cwd)" = "$REPO" ] && kill -KILL "$CLI" 2>/dev/null; wait "$CLI" 2>/dev/null
start_flamed
sleep 7   # past FLAME_ADMIT_TIMEOUT: the reaper sweeps the ADMITTING row
arm_flamed submit.after_spec
submit_bg admitted-by-reaper SUCCEEDED $Q -- sh -c 'echo late > out/x'
await_crash flamed submit.after_spec; start_flamed
wait_state "$JID" SUCCEEDED
for p in decide.after_intent decide.after_result; do
  arm_flamed $p
  submit_bg "$p" SUCCEEDED $Q -- sh -c "echo $p > out/p"
  await_crash flamed $p; start_flamed
  wait_state "$JID" SUCCEEDED
done
arm_flamed complete.after_charge
submit_bg fail-charged FAILED $Q --max-attempts 2 -- sh -c 'exit 5'
await_crash flamed complete.after_charge; start_flamed
wait_state "$JID" FAILED
arm_flamed loss.before_charge
submit lost-mid-run SUCCEEDED $Q -- sh -c 'sleep 15; echo ok > out/ok'; LOSTJ=$JID
wait_state "$LOSTJ" RUNNING && sleep 2
VMM=$(cat "$CG"/attempt-*/cgroup.procs 2>/dev/null | head -1)
note "SIGKILL agent a1 (pid $(pid_of a1)) mid-run; VMM pid ${VMM:-?}"
stop_proc a1 KILL
sleep 1
if [ -n "$VMM" ] && kill -0 "$VMM" 2>/dev/null; then bad "VMM $VMM survived its agent"; else note "VMM gone with its agent"; fi
await_crash flamed loss.before_charge; start_flamed
start_agent a1 "${AGENT_FLAGS[@]}"
wait_state "$LOSTJ" SUCCEEDED
# An agent crash charges every attempt it holds (PLAN.md D10), so each crash below runs
# with only its own job on the node, and the next starts once that job is decided.

echo "-- agent crash points"
for p in agent.before_upload agent.before_outcome agent.before_complete; do
  stop_proc a1; FLAME_CRASH_AT=$p start_agent a1 "${AGENT_FLAGS[@]}"
  submit "$p" SUCCEEDED $Q -- sh -c "echo $p > out/p"
  await_crash a1 $p
  start_agent a1 "${AGENT_FLAGS[@]}"
  wait_state "$JID" SUCCEEDED
done

echo "-- object store stopped for 10 s while jobs run and heartbeats continue"
S3J=()
for i in 1 2 3 4; do submit "s3-outage-$i" SUCCEEDED $Q -- sh -c "sleep 3; echo $i > out/i"; S3J+=("$JID"); done
sleep 2
if [ -n "${DEMO_SKIP_S3_STOP:-}" ]; then
  PENDING="s3-outage"; note "PENDING: object-store outage skipped (DEMO_SKIP_S3_STOP)"
else
  docker compose stop seaweedfs >/dev/null 2>&1 && note "seaweedfs stopped"
  sleep 10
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
for i in 1 2 3 4; do submit "ok-$i" SUCCEEDED $Q -- sh -c "echo $i > out/i"; done

echo "-- waiting for every accepted job to be terminal (no new requests)"
while read -r j st; do wait_state "$j" SUCCEEDED FAILED CANCELLED; done < "$EXPECT"
sleep 2
echo "-- jobs:"
psql "$FLAME_PG_URL" -qAt -F' ' -c "select job_id, state, reason, 'charged='||charged||'/'||max_attempts, 'dispatched='||dispatched, 'exec='||executions from $RUNID.jobs order by accepted_at" | sed 's/^/  /'
echo "-- oracle:"
n=$(psql "$FLAME_PG_URL" -qAt -c "select count(*) from $RUNID.jobs where job_id='$NOJOB'")
[ "$n" = 0 ] && echo "  PASS $NOJOB (submit died before its spec) was not accepted" || { echo "  FAIL $NOJOB has a row"; FAIL=1; }
n=$(psql "$FLAME_PG_URL" -qAt -c "select count(*) from $RUNID.jobs where dispatched > max_dispatches")
[ "$n" = 0 ] && echo "  PASS no job dispatched past max_dispatches" || { echo "  FAIL $n jobs over max_dispatches"; FAIL=1; }
left=$(cat "$CG"/attempt-*/cgroup.procs 2>/dev/null | wc -l)
[ "$left" = 0 ] && echo "  PASS no VMM left in $CG" || { echo "  FAIL $left processes left in $CG"; FAIL=1; }
$FLAME debug audit --expect "$EXPECT" || FAIL=1
echo "  submissions: $(( $(wc -l < "$EXPECT") + 1 )) ($(wc -l < "$EXPECT") accepted), elapsed $(( $(date +%s) - T0 ))s"
if [ $FAIL = 0 ] && [ -n "${PENDING:-}" ]; then echo "VERDICT: PENDING ($PENDING)"; exit 0; fi
verdict $FAIL
exit $FAIL
