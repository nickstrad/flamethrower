#!/usr/bin/env bash
# Final sequential replay of the reassigned lane; first fixture failure stops the chain.
set -uo pipefail
cd "$(dirname "$0")/../../.."
S=agent_work/adversarial/sol
E=$S/evidence/237
RUN=/root/runs/flamethrower-2026-12-22
mkdir -p "$E"
echo $$ > "$RUN/advsol237-replay.pid"
trap 'rc=$?; echo "$rc" > "$RUN/advsol237-replay.exit"' EXIT
printf 'case\tstate\texit\tsha\n' > "$E/replay.tsv"
sha=$(git rev-parse HEAD)
for id in s3-repair s3-expiry s7-gc s7-pages s2-decide s2-store s2-submit s3-backlog s7-damage; do
 echo "RUN $id at $sha"
 bash "$S/run.sh" "$id" "${1:-731}" > "$E/replay-$id.log" 2>&1
 rc=$?
 echo "$rc" > "$RUN/advsol237-$id.exit"
 if [ "$rc" != 0 ]; then
  printf '%s\tNOT REACHED (fixture failure; inspect log)\t%s\t%s\n' "$id" "$rc" "$sha" >> "$E/replay.tsv"
  tail -20 "$E/replay-$id.log"
  exit "$rc"
 fi
 state=PASS
 [ "$id" != s7-damage ] || state=LEAD
 printf '%s\t%s\t%s\t%s\n' "$id" "$state" "$rc" "$sha" >> "$E/replay.tsv"
 echo "$id $state"
done
