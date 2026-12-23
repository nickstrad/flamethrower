#!/usr/bin/env bash
# Supplemental integration gate against the campaign's OWN services, without a shared restart.
set -euo pipefail
cd "$(dirname "$0")/../../.."
export GOMAXPROCS=2 GOFLAGS=-p=2
E=agent_work/adversarial/sol/evidence/237
FLAME_PG_PORT=35432 FLAME_S3_PORT=38333 make -s test-int TESTFLAGS=-v > "$E/owned-integration.log" 2>&1
python3 - "$E/owned-integration.log" <<'PY'
import fnmatch,re,sys
from pathlib import Path
text=Path(sys.argv[1]).read_text();skips=re.findall(r'^\s*--- SKIP: (\S+)',text,re.M)
allowed=[l.split()[0] for l in Path('agent_work/scripts/gate-skip-allowlist.txt').read_text().splitlines() if l.strip() and not l.startswith('#')]
bad=[s for s in skips if not any(fnmatch.fnmatchcase(s,p) for p in allowed)]
assert not bad,('unallowlisted integration skips',bad)
assert re.search(r'^=== RUN',text,re.M),'no tests executed'
print('Owned test-int PASS; skipped',len(skips),'all explicitly allowlisted')
PY
bash agent_work/scripts/check-agent-work.sh origin/main
git diff --check origin/main
test -z "$(git diff origin/main -- internal cmd)"
echo 'Scoped validation PASS; full standard gate remains explicitly PENDING(test-int) in its own log'
