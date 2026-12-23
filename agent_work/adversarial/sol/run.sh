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
echo "case=$case_id seed=$seed test_head=$(git rev-parse HEAD) landed_base=2b8d091"
cluster_run() {
 local driver
 driver=$(mktemp -d /tmp/flamethrower-sol-driver.XXXXXX)
 cp "$S/cluster.py" "$S/host_runs.py" "$driver/"
 python3 "$driver/cluster.py" "$1"
}
case "$case_id" in
 s7-pages-mutation) exec bash "$S/mutate237.sh" ;;
 s2-store) bash "$S/overlay237.sh" s2-store-object "$seed"; exec bash "$S/overlay237.sh" s2-store-cache "$seed" ;;
 s2-submit) bash "$S/overlay237.sh" s2-submit-control "$seed"; go build -o bin/sol-storetool "./$S/storetool"; python3 "$S/lane237.py" "$case_id" | tee "$S/evidence/237/submit-window-final.log"; python3 "$S/verify-submit237.py"; exit ;;
 s3-repair|s7-gc|s3-backlog|s7-damage) go build -o bin/sol-storetool "./$S/storetool"; exec python3 "$S/lane237.py" "$case_id" ;;
 s2-decide|s3-expiry|s7-pages) exec bash "$S/overlay237.sh" "$case_id" "$seed" ;;
 s0-preflight) exec bash "$S/preflight.sh" "$seed" ;;
 s0-keys) pkg=domain; test="TestSolKeys|TestKeyRoundTrip|TestKeyKindsAreNotPrefixes" ;;
 s1-drive) pkg=guestio; test=TestSolDrive ;;
 s1-classify) pkg=domain; test=TestSolClassify ;;
 s4-handoff) pkg=control; test="TestSolHandoff|TestRegisterDuplicateReorderFamily|TestDrainVersusClaimFamily" ;;
 s4-cancel) pkg=control; test="TestSolCancel|TestCancelVersusLateSuccessExpiryRenewalFamily" ;;
 s6-prefix) pkg=agent; test="TestSolLogPrefix|TestLogSpoolPropertySegmentsArePrefixOfConsole" ;;
 s4-left-down|s5-placement|s5-endpoints|s8-reserve) cluster_run "$case_id"; exit $? ;;
 s8-admit) cluster_run "$case_id"; exec go test -count=1 -v ./internal/httpapi -run "^TestAdmission" -rapid.seed="$seed" -rapid.checks=20 ;;
 s6-follow) exec bash "$S/capture.sh" ;;

 *) echo "unknown case $case_id"; exit 2 ;;
esac
scratch=$(mktemp -d /tmp/flamethrower-sol-overlay.XXXXXX)
trap 'rm -rf "$scratch"' EXIT
python3 - "$PWD" "$pkg" "$scratch/overlay.json" <<'PYCODE'
import json,sys
from pathlib import Path
root,pkg,dest=sys.argv[1:]
replace={root+'/internal/'+pkg+'/adv_sol_test.go':root+'/agent_work/adversarial/sol/'+pkg+'_test.go.txt'}
if pkg=='agent':replace[root+'/internal/agent/adv_sol_upload_test.go']=root+'/agent_work/adversarial/sol/upload_test.go.txt'
json.dump({'Replace':replace},open(dest,'w'))
PYCODE
go test -overlay "$scratch/overlay.json" -count=1 -p 1 -timeout 5m -v "./internal/$pkg" -run "^($test)" -rapid.seed="$seed" -rapid.checks=20

if [ "$case_id" = s1-classify ]; then python3 "$S/local.py"; fi

if [ "$case_id" = s6-prefix ]; then bash "$S/capture.sh" s6-caps; fi

if [ "$case_id" = s4-cancel ]; then cluster_run s4-cancel-cli; fi
