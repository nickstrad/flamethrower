#!/usr/bin/env bash
set -euo pipefail
case_id=$1; seed=${2:-731}; pkg=control; source=control237
case "$case_id" in
 s2-submit-control) test=TestSol237Submit ;;
 s2-decide) test=TestSol237Decide ;;
 s3-expiry) test=TestSol237Expiry ;;
 s7-pages) test=TestSol237Pages ;;
 s2-store-object) pkg=objstore; source=store237; test='TestSol237StoreRestart|TestS3RetryRidesOut503s|TestS3RetryStopsAtBound|TestSol237CallDeadline' ;;
 s2-store-cache) pkg=agent; source=cache237; test=TestSol237Cache ;;
 *) exit 2 ;;
esac
scratch=$(mktemp -d /tmp/flamethrower-sol237-overlay.XXXXXX)
trap 'rm -rf "$scratch"' EXIT
python3 - "$PWD" "$pkg" "$source" "$scratch/overlay.json" <<'PY'
import json,sys
r,p,s,d=sys.argv[1:];json.dump({'Replace':{r+'/internal/'+p+'/adv_sol237_test.go':r+'/agent_work/adversarial/sol/'+s+'_test.go.txt'}},open(d,'w'))
PY
go test ${SOL237_RACE:+-race} -overlay "$scratch/overlay.json" -count=1 -p 1 -timeout 8m -v "./internal/$pkg" -run "^$test" -rapid.seed="$seed" -rapid.checks="${SOL237_CHECKS:-10}" -rapid.v
