#!/usr/bin/env bash
# probe-s8.sh — slice 8 boundary probes on x86_64 (make probe-s8). Not part of the gate:
# it boots microVMs (one agent, one VM at a time, through the host's slot locks).
#
# 1. Admission refill (PLAN.md slice 8: "admission never accepts past the configured
#    bound"). flamed runs with FLAME_SUBMIT_BURST=2 and FLAME_SUBMIT_RATE=0.5 (a token
#    every 2 s). While a long job runs, three raw submits arrive at once: exactly two are
#    admitted and the third gets a fast 429 with Retry-After. Let lo be the earliest
#    start of those three and hi the latest end of an admitted one; the first admission
#    happened in [lo, hi], and the bucket holds 0.5 x (t - that instant) tokens after it.
#    Three more submits sent at lo + 1.8 s, all answered before lo + 2 s, must all be
#    refused; three sent at hi + 2.2 s must admit exactly one (each must be answered
#    before lo + 4 s, or the bucket could hold two). Every admission obeys
#    admitted <= 2 + 0.5 x (t - lo). Refused IDs have no jobs row and no spec.json; one
#    of them resent at hi + 4.3 s is admitted. The long job keeps its one attempt and its
#    output, and every admitted job's output is verified by the audit.
# 2. Disk reserve to the 4 KiB block (PLAN.md section 4 step 3; the agent advertises
#    (statvfs free - reserve) >> 20 MiB, never below 0). The agent's state directory is a
#    private 640 MiB tmpfs with --disk-reserve-mib 128; a filler file sets the free bytes
#    exactly (re-measured after each window). A job needing D MiB of disk is offered
#    nothing at reserve - 4 KiB, where the node sends no claim at all (the subtraction
#    must not wrap; "the agent claims nothing while free disk is below the reserve plus
#    every staged drive"), nor at reserve + D MiB - 4 KiB (advertises D - 1), where the
#    node keeps claiming (counted in the claims table, at least 4 claims per 3 s window);
#    at reserve + D MiB + 4 KiB it is granted and runs to the right output.
# Negative legs: an admitted ID added to the refused list is found by the row and spec
# queries; the claims counter sees claims in the second window (so the first window's
# zero is the gate, not a blind counter).
# Unjailed on purpose (--jailer=off; demo-s8 covers the jailer). Prints VERDICT: PASS / FAIL.
set -u
# The whole body is one { ... } group, so bash parses it all before running any of it
# and an edit to this file during a run cannot shift what the run executes
# (agent_work/pain-points/2026-12-23-edited-running-demo-script.md).
{
. "$(dirname "$0")/lib-demo.sh"
cd "$REPO"
if [ "$(uname -m)" != x86_64 ]; then echo "  FAIL x86_64 hosts only (PLAN.md D26)"; echo "VERDICT: FAIL"; exit 1; fi
demo_init probe-s8
export FLAME_MAX_SUBMITS=4 FLAME_SUBMIT_RATE=0.5 FLAME_SUBMIT_BURST=2
FAIL=0
T0=$(date +%s)
note() { printf '  [%4ss] %s\n' $(( $(date +%s) - T0 )) "$*"; }
ok() { echo "  PASS $*"; }
no() { echo "  FAIL $*"; FAIL=1; }
sql() { psql "$FLAME_PG_URL" -qAt -F' ' -c "set search_path=$RUNID; $1" 2>&1 | grep -v '^SET$'; }
sub() { $FLAME job submit "$@" 2>&1 >/dev/null | sed -n 's/^job_id //p' | head -1; }
state() { sql "select state from jobs where job_id='$1'"; }
wait_done() { # JOB [tenths]
  for _ in $(seq 1 "${2:-900}"); do case $(state "$1") in SUCCEEDED*|FAILED*|TIMED_OUT*|CANCELLED*) return 0;; esac; sleep 0.1; done; return 1
}
now() { date +%s.%N; }
calc() { awk "BEGIN { printf \"%.6f\", $* }"; } # printf: awk's print would round epoch seconds to 1.76e+09
sleep_until() { local d; d=$(awk -v t="$1" -v n="$(now)" 'BEGIN { d = t - n; print (d > 0 ? d : 0) }'); sleep "$d"; }
MNT=$W/state/r
cleanup_probe() {
  for f in "$W"/pids/*; do [ -e "$f" ] && stop_proc "$(basename "$f")"; done
  mountpoint -q "$MNT" 2>/dev/null && umount "$MNT"
  demo_cleanup
}
trap cleanup_probe EXIT
EXPECT=$W/expect; : > "$EXPECT"

echo "== probe-s8: admission refill and disk reserve boundaries (schema/prefix $RUNID)"
docker compose up -d --wait >/dev/null 2>&1 || { no "compose up"; verdict 1; exit 1; }
bin/flamed migrate >/dev/null && start_flamed || { verdict 1; exit 1; }
$FLAME image push probe:v1 images/out/x86_64 >/dev/null || { no "image push"; verdict 1; exit 1; }

echo "-- 1. admission: burst 2, one token every 2 s"
start_agent a --jailer=off --vcpus 1 --mem-mib 512
E=$(sub --image probe:v1 -- sh -c 'sleep 15; echo established > out/e')
TE=$(now)
[ -n "$E" ] || { no "the long job was not admitted"; verdict 1; exit 1; }
echo "$E SUCCEEDED $(tree_sha e established)" >> "$EXPECT"
for _ in $(seq 1 900); do [ "$(sql "select count(*) from attempts where job_id='$E' and command_started")" = 1 ] && break; sleep 0.1; done
EA=$(sql "select attempt_id from attempts where job_id='$E' and command_started")
[ -n "$EA" ] || { no "the long job never started"; verdict 1; exit 1; }
note "long job $E running (attempt $EA)"
sleep_until "$(calc "$TE + 2.5")" # the token the long job took is back: the bucket is full

BODY='{"image":"probe:v1","command":["sh","-c","echo burst > out/b"]}'
: > "$W/requests"
put_one() { # LABEL ID: one raw submit; appends "LABEL ID CODE START END RETRY_AFTER"
  local t0 t1 code ra
  t0=$(now)
  code=$(curl -s -o /dev/null -D "$W/hdr-$2" -w '%{http_code}' -X PUT -H "Authorization: Bearer $FLAME_API_TOKEN" \
    -H 'Content-Type: application/json' -d "$BODY" "$FLAME_URL/v1/jobs/$2")
  t1=$(now)
  ra=$(tr -d '\r' < "$W/hdr-$2" | sed -n 's/^[Rr]etry-[Aa]fter: *\([0-9]*\).*/\1/p')
  echo "$1 $2 $code $t0 $t1 ${ra:--}" >> "$W/requests"
}
burst() { # LABEL: three submits at once; waits only for these three
  local pids=() id
  for _ in 1 2 3; do
    id=$(uuidgen | tr -d '-')
    put_one "$1" "$id" & pids+=($!)
  done
  wait "${pids[@]}"
}
rows() { awk -v l="$1" '$1 == l' "$W/requests"; }
n_code() { rows "$1" | awk -v c="$2" '$3 == c' | wc -l; }

burst full
LO=$(rows full | awk 'NR == 1 || $4 < m { m = $4 } END { print m }')
HI=$(rows full | awk '$3 == 200 && $5 > m { m = $5 } END { print m }')
[ "$(n_code full 200)" = 2 ] && [ "$(n_code full 429)" = 1 ] && ok "full bucket: 2 of 3 simultaneous submits admitted, 1 refused" \
  || no "full bucket: $(rows full | awk '{print $3}' | tr '\n' ' ')"
note "first admission in [lo, hi], hi - lo = $(calc "$HI - $LO") s"

sleep_until "$(calc "$LO + 1.8")"
burst before
late=$(rows before | awk -v b="$(calc "$LO + 2")" '$5 >= b' | wc -l)
if [ "$late" != 0 ]; then no "before-refill leg inconclusive: $late answers came after lo + 2 s (host too slow)"
elif [ "$(n_code before 429)" = 3 ]; then ok "0.2 s before the refill: 3 of 3 refused"
else no "before the refill: $(rows before | awk '{print $3}' | tr '\n' ' ')"; fi

sleep_until "$(calc "$HI + 2.2")"
burst after
late=$(rows after | awk -v b="$(calc "$LO + 4")" '$5 >= b' | wc -l)
if [ "$late" != 0 ]; then no "after-refill leg inconclusive: $late answers came after lo + 4 s (host too slow)"
elif [ "$(n_code after 200)" = 1 ] && [ "$(n_code after 429)" = 2 ]; then ok "0.2 s after the refill: exactly 1 of 3 admitted"
else no "after the refill: $(rows after | awk '{print $3}' | tr '\n' ' ')"; fi

st=$(state "$E")
[ "$st" = RUNNING ] && ok "the long job was RUNNING through the bursts" || no "the long job is $st after the bursts"

bad=$(awk '$3 != 200 && $3 != 429' "$W/requests" | wc -l)
[ "$bad" = 0 ] || no "$bad submits answered neither 200 nor 429"
slow=$(awk '$3 == 429 && ($5 - $4 >= 1 || $6 == "-" || $6 < 1)' "$W/requests" | wc -l)
[ "$slow" = 0 ] && ok "every refusal took < 1 s and carried Retry-After >= 1" || no "$slow refusals slow or without Retry-After"
awk '$3 == 429 { print $2 }' "$W/requests" | sort > "$W/refused"
awk '$3 == 200 { print $2 }' "$W/requests" | sort > "$W/admitted"
rows_for() { sql "select job_id from jobs" | sort | comm -12 - "$1" | wc -l; }
specs_for() { $FLAME debug bucket-ls jobs/ | grep '/spec.json$' | sed 's#.*jobs/\([0-9a-f]*\)/spec.json#\1#' | sort | comm -12 - "$1" | wc -l; }
r=$(rows_for "$W/refused"); s=$(specs_for "$W/refused")
[ "$r" = 0 ] && [ "$s" = 0 ] && ok "the $(wc -l < "$W/refused") refused IDs have no jobs row and no spec.json" \
  || no "refused IDs: $r rows, $s spec.json"
{ cat "$W/refused"; head -1 "$W/admitted"; } | sort > "$W/refused-plus-one"
[ "$(rows_for "$W/refused-plus-one")" = 1 ] && [ "$(specs_for "$W/refused-plus-one")" = 1 ] \
  && neg_ok "an admitted ID added to the refused list is found in the rows and the specs" \
  || neg_bad "the refused-ID queries did not find an admitted ID added to the list"

RETRY=$(head -1 "$W/refused")
sleep_until "$(calc "$HI + 4.3")"
put_one retry "$RETRY"
if [ "$(n_code retry 200)" = 1 ]; then ok "a refused ID resent at hi + 4.3 s was admitted"; echo "$RETRY" >> "$W/admitted"
else no "resend of $RETRY: $(rows retry | awk '{print $3}')"; fi
over=$(sort -k5,5n "$W/requests" | awk -v lo="$LO" '$3 == 200 { n++ } { if (n > 2 + 0.5 * ($5 - lo) + 1e-9) print $5 - lo, n }')
[ -z "$over" ] && ok "admitted <= 2 + 0.5 x (t - lo) at every answer ($(wc -l < "$W/admitted") admitted)" || no "admitted past the bound: $over"

for j in $(cat "$W/admitted"); do echo "$j SUCCEEDED $(tree_sha b burst)" >> "$EXPECT"; done
for j in "$E" $(cat "$W/admitted"); do wait_done "$j" 1200 || no "job $j did not finish"; done
n=$(sql "select count(*) from attempts where job_id='$E'"); a=$(sql "select winner from jobs where job_id='$E'")
[ "$(state "$E")" = SUCCEEDED ] && [ "$n" = 1 ] && [ "$a" = "$EA" ] && ok "the long job SUCCEEDED on its one attempt" \
  || no "the long job: $(state "$E"), $n attempts, winner $a (started $EA)"
stop_proc a

echo "-- 2. disk reserve to the 4 KiB block"
RES=128
mkdir -p "$MNT" && mount -t tmpfs -o size=640m flame-probe-s8 "$MNT" || { no "mount tmpfs"; verdict 1; exit 1; }
start_agent r --jailer=off --vcpus 1 --mem-mib 512 --disk-reserve-mib $RES --cache-mib 192
for _ in $(seq 1 100); do grep -q '"registered"' "$W/logs/r.log" && break; sleep 0.1; done
NODE=$(cat "$MNT/node_id" 2>/dev/null)
SID=$(sql "select session_id from nodes where node_id='$NODE'")
[ -n "$SID" ] || { no "agent r did not register"; verdict 1; exit 1; }
FILL=$MNT/fill; : > "$FILL"
free_bytes() { stat -f -c '%a %S' "$MNT" | awk '{ print $1 * $2 }'; }
BLK=$(stat -f -c '%S' "$MNT")
set_free() { # BYTES: grow or shrink the filler so statvfs reports exactly BYTES available
  local size new
  size=$(stat -c %s "$FILL"); new=$(( size + $(free_bytes) - $1 ))
  [ "$new" -ge 0 ] || return 1
  if [ "$new" -gt "$size" ]; then fallocate -l "$new" "$FILL"; else truncate -s "$new" "$FILL"; fi
  [ "$(free_bytes)" = "$1" ]
}
claims() { sql "select count(*) from claims where session_id='$SID'"; }
# no_grant DESC BYTES JOB idle|claiming: with BYTES free, the node is granted nothing for
# 3 s; "idle": it sends no claim at all (below the reserve the agent claims nothing);
# "claiming": it keeps claiming (at least 4 claims), so the refusal is flamed's fit check.
no_grant() {
  set_free "$2" || { no "$1: could not set free space to $2 bytes (have $(free_bytes)); the job has $(sql "select count(*) from attempts where job_id='$3'") attempts"; return; }
  local c0 c1 g
  sleep 1 # a claim already in flight when the free space changed is not this window's
  c0=$(claims); sleep 3; c1=$(claims)
  g=$(sql "select count(*) from attempts where job_id='$3'")
  if [ "$(free_bytes)" != "$2" ]; then no "$1: free space drifted to $(free_bytes) during the window"
  elif [ "$4" = idle ] && [ $(( c1 - c0 )) != 0 ]; then no "$1: $(( c1 - c0 )) claims in 3 s below the reserve; want none"
  elif [ "$4" = claiming ] && [ $(( c1 - c0 )) -lt 4 ]; then no "$1: only $(( c1 - c0 )) claims in 3 s: no grant would prove nothing"
  elif [ "$g" = 0 ]; then ok "$1: $2 bytes free, $(( c1 - c0 )) claims in 3 s, nothing granted"
  else no "$1: $2 bytes free, job granted $g attempts"; fi
}
R=$(( RES << 20 ))
set_free $(( R - BLK )) || no "could not set free space"
J=$(sub --image probe:v1 -- sh -c 'echo reserve-ok > out/r')
[ -n "$J" ] || { no "reserve job not admitted"; verdict 1; exit 1; }
echo "$J SUCCEEDED $(tree_sha r reserve-ok)" >> "$EXPECT"
D=$(sql "select disk_mib from jobs where job_id='$J'")
note "block $BLK bytes, reserve $RES MiB, job needs $D MiB of disk"
no_grant "reserve - 1 block" $(( R - BLK )) "$J" idle
no_grant "reserve + job - 1 block (advertises $(( D - 1 )) MiB)" $(( R + (D << 20) - BLK )) "$J" claiming
set_free $(( R + (D << 20) + BLK )) || no "could not set free space to reserve + job + 1 block"
for _ in $(seq 1 50); do [ "$(sql "select count(*) from attempts where job_id='$J'")" != 0 ] && break; sleep 0.1; done
g=$(sql "select count(*) from attempts where job_id='$J'")
[ "$g" = 1 ] && ok "reserve + job + 1 block ($(( R + (D << 20) + BLK )) bytes free): granted within 5 s" \
  || no "reserve + job + 1 block: $g attempts after 5 s"
wait_done "$J" 1200; [ "$(state "$J")" = SUCCEEDED ] && ok "the reserve job SUCCEEDED" || no "the reserve job: $(state "$J")"
stop_proc r
umount "$MNT"

$FLAME debug audit --expect "$EXPECT" > "$W/audit.txt" \
  && ok "audit: every job terminal, every winner verified; the $(wc -l < "$EXPECT") fixture jobs have their expected output" \
  || { no "audit"; grep FAIL "$W/audit.txt" | head; }
verdict $FAIL
exit $FAIL
}
