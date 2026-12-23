#!/usr/bin/env bash
# A scratch Go overlay removes paging; no product file is edited.
set -euo pipefail
cd "$(dirname "$0")/../../.."
D=$(mktemp -d /tmp/flamethrower-sol237-mutation.XXXXXX)
trap 'rm -rf "$D"' EXIT
python3 - "$PWD" "$D" <<'PY'
from pathlib import Path
import json,sys
r,d=map(Path,sys.argv[1:]);src=r/'internal/control/maintenance.go';text=src.read_text();old='if next == "" || len(page) == 0 {';assert old in text
(d/'maintenance.go').write_text(text.replace(old,'if true {',1))
json.dump({'Replace':{str(src):str(d/'maintenance.go'),str(r/'internal/control/adv_sol237_test.go'):str(r/'agent_work/adversarial/sol/control237_test.go.txt')}},open(d/'overlay.json','w'))
PY
set +e
go test -overlay "$D/overlay.json" -count=1 -p 1 -timeout 3m -v ./internal/control -run '^TestSol237Pages$' > "$D/log" 2>&1
rc=$?
set -e
cat "$D/log"
[ "$rc" != 0 ] && grep -q 'rebuild.*Specs:' "$D/log" || { echo 'MUTATION: FAIL (expected projection rejection absent)'; exit 1; }
echo 'MUTATION: PASS (pagination removal detected; product files untouched)'
