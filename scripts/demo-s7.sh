#!/usr/bin/env bash
# demo-s7.sh — slice 7 harness: rebuild and offline garbage collection (PLAN.md slice 7).
#
# A workload runs on two agents; with work still running the database is dropped,
# migrated and rebuilt from the bucket, then rebuilt again; flamed restarts in a new
# epoch and the old agents are fenced. Then flamed is stopped and `flamed gc --delete`
# runs offline (a flamed started during it is refused by the maintenance lock), and
# flamed restarts.
# Oracle: the rebuilt rows are the section 3.2 projection of the bucket (every spec has
# a row; a job with a result has its terminal state, reason, winner, exit code and
# decided_at and the stored decision equals result.json; every other job is PENDING with
# zero counts); the second rebuild changes nothing (row digest equal); agents of the old
# epoch were fenced (they registered again) and no attempt of the old epoch won after the
# rebuild; unfinished jobs ran again and finished; after GC every retained spec, result,
# image manifest and winning attempt is read back and verified, blob by blob, and the
# deletable set is empty; when the serve lock's Postgres session is terminated
# (pg_terminate_backend, as a Postgres restart would), flamed notices within a few
# seconds and exits non-zero rather than serve unlocked. Prints VERDICT: PASS / FAIL.
set -u
. "$(dirname "$0")/lib-demo.sh"
cd "$REPO"
demo_init demo-s7
export FLAME_SIGNED_TTL=20s FLAME_ADMIT_TIMEOUT=5s
FAIL=0
T0=$(date +%s)
note() { printf '  [%4ss] %s\n' $(( $(date +%s) - T0 )) "$*"; }
ok() { echo "  PASS $*"; }
no() { echo "  FAIL $*"; FAIL=1; }
sql() { psql "$FLAME_PG_URL" -qAt -F' ' -c "set search_path=$RUNID; $1" 2>&1 | grep -v '^SET$'; }
rowdigest() { sql "select md5(string_agg(concat_ws('|', job_id, state, reason, winner, exit_code, decided_at, md5(decision), request_sha256, accepted_at, md5(spec), charged, dispatched), ',' order by job_id)) from jobs"; }
echo "== demo-s7: rebuild and offline GC (schema/prefix $RUNID)"
docker compose up -d --wait >/dev/null 2>&1 || { no "compose up"; verdict 1; exit 1; }
bin/flamed migrate >/dev/null && start_flamed || { verdict 1; exit 1; }
start_agent a1 --vcpus 1 --mem-mib 512
start_agent a2 --vcpus 1 --mem-mib 512
$FLAME image push demo:v1 images/out/x86_64 >/dev/null || { verdict 1; exit 1; }
sub() { $FLAME job submit "$@" 2>&1 >/dev/null | sed -n 's/^job_id //p' | head -1; }

echo "-- workload"
for i in 1 2 3 4; do sub --image demo:v1 -- sh -c "echo $i > out/i" >> "$W/jobs"; done
sub --image demo:v1 --max-attempts 2 -- sh -c 'echo failing; exit 3' >> "$W/jobs"
for _ in $(seq 1 300); do [ "$(sql "select count(*) from jobs where state in ('SUCCEEDED','FAILED')")" = 5 ] && break; sleep 0.2; done
note "5 jobs decided"
for i in 1 2 3 4; do sub --image demo:v1 -- sh -c "sleep $((3 + i)); echo long-$i > out/l" >> "$W/jobs"; done
for i in 1 2; do sub --image demo:v1 -- sh -c "echo queued-$i > out/q" >> "$W/jobs"; done
# An input uploaded by a submit that is then refused: its blob is reachable from nothing.
head -c 4096 /dev/urandom > "$W/orphan.bin"
$FLAME job submit --image demo:v1 --arch arm64 --input x="$W/orphan.bin" -- true >/dev/null 2>&1 && no "arm64 job on x86 image accepted"
for _ in $(seq 1 200); do [ "$(sql "select count(*) from jobs where state='RUNNING'")" = 2 ] && break; sleep 0.1; done
note "$(sql "select count(*) from jobs where state='RUNNING'") jobs running, $(sql "select count(*) from jobs where state='PENDING'") pending: dropping the database"
OLD_EPOCH=$(sql "select epoch_id from meta")
# Prefer a running attempt; any attempt of the old epoch is unknown after the rebuild.
read -r OLD_AID OLD_SID < <(sql "select attempt_id, session_id from attempts order by (state='RUNNING') desc, attempt_id desc limit 1")

echo "-- drop, migrate, rebuild, rebuild again (agents stay up)"
stop_proc flamed
psql "$FLAME_PG_URL" -qc "drop schema $RUNID cascade" 2>/dev/null
bin/flamed migrate >/dev/null
bin/flamed rebuild | sed 's/^/  /'
D1=$(rowdigest)
specs=$($FLAME debug bucket-ls jobs/ | grep -c '/spec.json$')
rows=$(sql "select count(*) from jobs")
[ "$specs" = "$rows" ] && ok "one row per spec ($rows)" || no "$rows rows for $specs specs"
n=$(sql "select count(*) from jobs where state not in ('PENDING','SUCCEEDED','FAILED','CANCELLED') or (state='PENDING' and (charged+dispatched+executions > 0 or decision is not null))")
[ "$n" = 0 ] && ok "every unfinished job is PENDING with zero counts" || no "$n rows outside the projection"
$FLAME debug audit --require-terminal=false > "$W/audit-rebuild.txt" && ok "terminal rows equal their result.json (state, reason, winner, exit code, decision bytes)" \
  || { no "audit after rebuild"; grep FAIL "$W/audit-rebuild.txt" | head -5; }
bin/flamed rebuild | sed 's/^/  /'
[ "$(rowdigest)" = "$D1" ] && ok "the second rebuild changed nothing (row digest $D1)" || no "second rebuild changed rows"
NEW_EPOCH=$(sql "select epoch_id from meta")
[ "$NEW_EPOCH" != "$OLD_EPOCH" ] && ok "new epoch $NEW_EPOCH (was $OLD_EPOCH)" || no "epoch unchanged"

echo "-- flamed back; old agents fenced; unfinished jobs run again"
# Keep flamed down a little longer (still under the agents' 8 s self-fence) so a running
# attempt finishes meanwhile and its Complete reaches the new epoch late.
sleep 4
start_flamed || { verdict 1; exit 1; }
for _ in $(seq 1 600); do [ "$(sql "select count(*) from jobs where state not in ('SUCCEEDED','FAILED','CANCELLED')")" = 0 ] && break; sleep 0.2; done
note "all $(sql "select count(*) from jobs") jobs terminal"
for a in a1 a2; do
  r=$(grep -c '"registered"' "$W/logs/$a.log"); f=$(grep -c 'fenced\|unknown_session\|expired' "$W/logs/$a.log")
  [ "$r" -ge 2 ] && ok "$a was fenced and registered again ($r registrations)" || no "$a registrations: $r"
done
# A late Complete from the old epoch, replayed exactly as the agent sends it.
resp=$(curl -s -w ' HTTP %{http_code}' -X POST -H "Authorization: Bearer $FLAME_JOIN_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"session_id\":\"$OLD_SID\"}" "$FLAME_URL/v1/attempts/$OLD_AID/complete")
echo "$resp" | grep -q 'HTTP 409' && ok "late Complete of old-epoch attempt $OLD_AID refused: $resp" || no "late Complete of $OLD_AID: $resp"
n=$(sql "select count(*) from jobs j where winner is not null and decided_at > (select started_at from meta) and not exists (select 1 from attempts a where a.attempt_id = j.winner)")
[ "$n" = 0 ] && ok "no old-epoch attempt won after the rebuild" || no "$n jobs won by attempts this epoch never granted"
$FLAME debug audit > "$W/audit-after.txt" && ok "audit: every job terminal, every winner verified" || { no "audit"; grep FAIL "$W/audit-after.txt" | head; }

echo "-- offline GC"
$FLAME gc | head -2 | sed 's/^/  flame gc: /'
for a in a1 a2; do stop_proc "$a"; done
stop_proc flamed
start_proc gc "$REPO/bin/flamed" gc --delete
sleep 2
if bin/flamed serve > "$W/logs/serve-during-gc.log" 2>&1; then no "flamed served while gc --delete held the lock"
else ok "flamed refused to serve during gc --delete: $(tail -1 "$W/logs/serve-during-gc.log")"; fi
P=$(pid_of gc); wait "$P"; rc=$?; rm -f "$W/pids/gc"
sed 's/^/  /' "$W/logs/gc.log"
[ $rc = 0 ] || no "flamed gc --delete exited $rc"
start_flamed || { verdict 1; exit 1; }
$FLAME debug audit --blobs > "$W/audit-gc.txt" && ok "after GC: every spec, result, manifest and winner read back and verified, blob by blob" \
  || { no "audit after GC"; grep FAIL "$W/audit-gc.txt" | head; }
grep 'blobs read back' "$W/audit-gc.txt" | sed 's/^ */  /'
left=$($FLAME gc | sed -n 2p)
echo "$left" | grep -q 'deletable: 0 losing-attempt files, 0 old-epoch attempt files, 0 unreachable blobs' && ok "nothing left to collect" || no "after GC: $left"

echo "-- serve lock lost"
LP=$(grep '"flamed serving"' "$W/logs/flamed.log" | tail -1 | sed -n 's/.*"serve_lock_backend":\([0-9]*\).*/\1/p')
P=$(pid_of flamed)
if [ -z "$LP" ]; then no "flamed did not log its serve-lock backend"
else
  t=$(psql "$FLAME_PG_URL" -qAt -c "select pg_terminate_backend($LP)")
  note "terminated the serve lock's backend $LP ($t)"
  for _ in $(seq 1 100); do kill -0 "$P" 2>/dev/null || break; sleep 0.1; done
  if kill -0 "$P" 2>/dev/null; then no "flamed still serving 10 s after losing its serve lock"
  else wait "$P"; rc=$?; rm -f "$W/pids/flamed"
    [ $rc != 0 ] && ok "flamed exited $rc after losing its serve lock: $(grep -o 'serve lock lost[^"]*' "$W/logs/flamed.log" | tail -1)" \
      || no "flamed exited 0 after losing its serve lock"
  fi
fi
verdict $FAIL
exit $FAIL
