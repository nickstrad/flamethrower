#!/usr/bin/env bash
# demo-s6.sh — slice 6 harness: seeing it run (PLAN.md slice 6).
#
# A job prints a timestamped line every second for a minute; `flame job logs -f` follows
# it from another process while it runs. For each line the harness prints the delay
# between the guest printing it (guest wall clock from adjtimex, which tracks the host's)
# and the follower showing it. Oracle: the bytes the follower showed equal the
# concatenation of the uploaded segments (read back after the job ends with
# `flame job logs`), byte for byte. Also prints `flame top --once` and the exported
# metrics while the job runs. Prints VERDICT: PASS / FAIL.
set -u
. "$(dirname "$0")/lib-demo.sh"
cd "$REPO"
demo_init demo-s6
FAIL=0
LINES=${DEMO_S6_LINES:-60}
echo "== demo-s6: following a running job (schema/prefix $RUNID)"
docker compose up -d --wait >/dev/null 2>&1 || { echo "  FAIL compose up"; verdict 1; exit 1; }
bin/flamed migrate >/dev/null && start_flamed || { verdict 1; exit 1; }
start_agent a1 --vcpus 1 --mem-mib 512
$FLAME image push demo:v1 images/out/x86_64 >/dev/null || { verdict 1; exit 1; }
SCRIPT='ts(){ adjtimex | awk "/tv_sec/{s=\$2}/tv_usec/{u=\$2}END{printf \"%d.%06d\", s, u}"; }
i=1; while [ $i -le '"$LINES"' ]; do echo "tick $i $(ts)"; i=$((i+1)); sleep 1; done; echo bye > out/done'
J=$($FLAME job submit --image demo:v1 --timeout 300 -- sh -c "$SCRIPT" 2>&1 >/dev/null | sed -n 's/^job_id //p')
echo "  job $J prints $LINES lines, one a second"
# The follower: raw bytes to one file, receive times per line to another.
( $FLAME job logs -f "$J" | tee "$W/follow.raw" | while IFS= read -r l; do
    case "$l" in tick*) echo "$(date +%s.%N) $l";; esac; done > "$W/follow.timed" ) &
FPID=$!
sleep 15
echo "-- flame top --once (while the job runs):"
$FLAME top --once 2>&1 | sed 's/^/  | /'
echo "-- /metrics (flamethrower series):"
M=$(curl -s "http://$FLAME_METRICS_LISTEN/metrics")
echo "$M" | grep '^flame' | grep -v '_bucket' | head -12 | sed 's/^/  | /'
echo "$M" | grep -q '^flame' && echo "  PASS metrics exported" || { echo "  FAIL no flamethrower metrics at $FLAME_METRICS_LISTEN"; FAIL=1; }
timeout 400 $FLAME job wait "$J" >/dev/null 2>&1
wait $FPID
echo "  job: $($FLAME job result "$J" | head -1)"
$FLAME job logs "$J" > "$W/final.raw"
n=$(grep -c ' tick ' "$W/follow.timed")
echo "  follower showed $n of $LINES lines while the job ran"
awk '{ d = $1 - $4; printf "%.3f\n", d }' "$W/follow.timed" | sort -n > "$W/delays"
if [ -s "$W/delays" ]; then
  echo "  delay guest-print → follower-show (s): min $(head -1 "$W/delays")  median $(sed -n "$(( (n+1)/2 ))p" "$W/delays")  p90 $(sed -n "$(( n*9/10 > 0 ? n*9/10 : 1 ))p" "$W/delays")  max $(tail -1 "$W/delays")"
  echo "  (segments are sealed and uploaded every 2 s; the follower polls every 0.5 s)"
fi
first=$(head -1 "$W/follow.timed" | awk '{print $1}'); last=$(tail -1 "$W/follow.timed" | awk '{print $1}')
[ -n "$first" ] && echo "  lines arrived over $(awk -v a="$first" -v b="$last" 'BEGIN{printf "%.1f", b-a}') s (live, not all at the end)"
[ "$n" = "$LINES" ] && echo "  PASS every line was shown" || { echo "  FAIL $n of $LINES lines shown"; FAIL=1; }
if cmp -s "$W/follow.raw" "$W/final.raw"; then
  echo "  PASS follower bytes ($(wc -c < "$W/follow.raw")) = concatenation of the uploaded segments"
else
  echo "  FAIL follower bytes differ from the uploaded segments ($(wc -c < "$W/follow.raw") vs $(wc -c < "$W/final.raw"))"; FAIL=1
fi
segs=$($FLAME debug bucket-ls "jobs/$J/" | grep -c '/log/')
echo "  segments in the bucket: $segs"
# Live means the first line arrived long before the job ended.
end=$(date +%s.%N)
awk -v a="$first" -v b="$end" -v l="$LINES" 'BEGIN{exit !(b-a > l/2)}' && echo "  PASS the first line arrived $(awk -v a="$first" -v b="$end" 'BEGIN{printf "%.0f", b-a}') s before the end" \
  || { echo "  FAIL lines were not shown live"; FAIL=1; }
verdict $FAIL
exit $FAIL
