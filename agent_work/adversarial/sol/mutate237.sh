#!/usr/bin/env bash
# Mutations exist only in scratch Go overlays; no product file is edited.
set -euo pipefail
cd "$(dirname "$0")/../../.."
kind=${1:-pages}
D=$(mktemp -d /tmp/flamethrower-sol237-mutation.XXXXXX)
trap 'rm -rf "$D"' EXIT
python3 - "$PWD" "$D" "$kind" <<'PY'
from pathlib import Path
import json,sys
r,d=map(Path,sys.argv[1:3]);kind=sys.argv[3]
if kind=='pages':
 src=r/'internal/control/maintenance.go';old='if next == "" || len(page) == 0 {';new='if true {';pkg='control';fixture='control237';test='TestSol237Pages'
else:
 src=r/'internal/agent/cache.go';pkg='agent';fixture='cache237';test='TestSol237Cache'
 if kind=='cache-pin':old='if e.ready && e.pins == 0 {';new='if e.ready {'
 elif kind=='cache-cap':old='if c.used+size <= c.cap {';new='if true {'
 else:raise SystemExit('unknown mutation')
text=src.read_text();assert old in text;(d/'mutant.go').write_text(text.replace(old,new,1))
json.dump({'Replace':{str(src):str(d/'mutant.go'),str(r/'internal'/pkg/'adv_sol237_test.go'):str(r/'agent_work/adversarial/sol'/(fixture+'_test.go.txt'))}},open(d/'overlay.json','w'))
(d/'package').write_text(pkg);(d/'test').write_text(test)
PY
pkg=$(cat "$D/package");test=$(cat "$D/test")
set +e
go test -overlay "$D/overlay.json" -count=1 -p 1 -timeout 3m -v "./internal/$pkg" -run "^$test$" > "$D/log" 2>&1
rc=$?
set -e
cat "$D/log"
case "$kind" in
 pages) expected='rebuild.*Specs:' ;;
 cache-pin|cache-cap) expected='over-cap acquire beside pin and reservations' ;;
esac
[ "$rc" != 0 ] && grep -q "$expected" "$D/log" || { echo 'MUTATION: FAIL (expected oracle rejection absent)'; exit 1; }
echo "MUTATION: PASS ($kind detected; product files untouched)"
