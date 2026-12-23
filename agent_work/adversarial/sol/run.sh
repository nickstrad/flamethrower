#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/../../.."
case_id=${1:?case ID required}; seed=${2:-731}
export GOMAXPROCS=2 GOFLAGS=-p=2
export FLAME_PG_URL='postgres://flame:flame-dev@127.0.0.1:35432/flame?sslmode=disable'
export FLAME_S3_ENDPOINT=http://127.0.0.1:38333
export FLAME_S3_ACCESS_KEY=flamed FLAME_S3_SECRET_KEY=flamed-dev-secret FLAME_S3_BUCKET=flamethrower-sol
export FLAME_TEST_PG_URL="$FLAME_PG_URL" FLAME_TEST_S3_ENDPOINT="$FLAME_S3_ENDPOINT"
export FLAME_TEST_S3_ACCESS_KEY="$FLAME_S3_ACCESS_KEY" FLAME_TEST_S3_SECRET_KEY="$FLAME_S3_SECRET_KEY" FLAME_TEST_S3_BUCKET="$FLAME_S3_BUCKET"
S=agent_work/adversarial/sol
case "$case_id" in
 s0-preflight) exec bash "$S/preflight.sh" "$seed" ;;
 s0-keys) pkg=domain; test=TestSolKeys ;;
 s1-drive) pkg=guestio; test=TestSolDrive ;;
 s1-classify) pkg=domain; test=TestSolClassify ;;
 s4-handoff) pkg=control; test=TestSolHandoff ;;
 s4-cancel) pkg=control; test=TestSolCancel ;;
 s6-prefix) pkg=agent; test=TestSolLogPrefix ;;
 s4-left-down|s5-placement) exec python3 "$S/cluster.py" "$case_id" ;;
 s5-endpoints|s6-follow|s8-admit|s8-reserve) echo "NOT RUN: $case_id implementation pending"; exit 77 ;;
 *) echo "unknown case $case_id"; exit 2 ;;
esac
scratch=$(mktemp -d /tmp/flamethrower-sol-overlay.XXXXXX)
trap 'rm -rf "$scratch"' EXIT
python3 - "$PWD" "$pkg" "$scratch/overlay.json" <<'PYCODE'
import json,sys
from pathlib import Path
root,pkg,dest=sys.argv[1:]
json.dump({'Replace':{root+'/internal/'+pkg+'/adv_sol_test.go':root+'/agent_work/adversarial/sol/'+pkg+'_test.go.txt'}},open(dest,'w'))
PYCODE
go test -overlay "$scratch/overlay.json" -count=1 -p 1 -timeout 5m -v "./internal/$pkg" -run "^$test" -rapid.seed="$seed" -rapid.checks=20

if [ "$case_id" = s1-classify ]; then python3 "$S/local.py"; fi
