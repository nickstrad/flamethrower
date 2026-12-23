#!/usr/bin/env bash
# Sequential replay of the lane. SOL-1 is a known property failure, not a clean test.
set -uo pipefail
cd "$(dirname "$0")/../../.."
S=agent_work/adversarial/sol
seed=${1:-731}
fail=0
: > "$S/evidence/replay.tsv"
for case_id in s0-preflight s0-keys s1-drive s1-classify s4-handoff s4-cancel s4-left-down s5-placement s5-endpoints s6-prefix s6-follow s8-admit s8-reserve; do
 start=$(date -u +%FT%TZ)
 bash "$S/run.sh" "$case_id" "$seed" > "$S/evidence/replay-$case_id.log" 2>&1
 code=$?
 if [ "$case_id" = s4-left-down ] && [ "$code" = 1 ] && grep -q 'SOL-1: left-down directory/cgroup cleanup oracle violated' "$S/evidence/replay-$case_id.log"; then
  status=VERIFIED_BREAK_SOL_1
 elif [ "$code" = 0 ]; then status=PASS
 else status=UNEXPECTED_FAILURE; fail=1
 fi
 printf '%s\t%s\t%s\t%s\n' "$case_id" "$code" "$status" "$start" | tee -a "$S/evidence/replay.tsv"
done
exit "$fail"
