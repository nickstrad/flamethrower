#!/usr/bin/env bash
# Test-only independent raw console tee; supported LogCapBytes knob for exact cap trials.
set -euo pipefail
cd "$(dirname "$0")/../../.."
w=$(mktemp -d /tmp/flamethrower-sol-capture.XXXXXX)
python3 - "$PWD" "$w" <<'PY'
import pathlib,json,sys
root,w=map(pathlib.Path,sys.argv[1:]);p=root/'internal/agent/attempt.go';s=p.read_text()
needle='\tvar console io.Writer = spool'
insert='''\t// Fixture-only independent, unbuffered raw console capture.
\tif dir := os.Getenv("SOL_RAW_CONSOLE"); dir != "" {
\t\traw, err := os.Create(filepath.Join(dir, plan.AttemptID.String()+".raw"))
\t\tif err != nil { return AttemptReport{}, err }
\t\tdefer raw.Close()
\t\tplan.Console = raw
\t}
'''
assert needle in s;s=s.replace(needle,insert+needle)
capline='\tlogCap := int64(plan.Resources.LogMiB) << 20'
small='''\t// Existing contract-test cap knob; cap only in exact-byte fixtures.
\tif cap := os.Getenv("SOL_TEST_LOG_CAP"); cap != "" {
\t\tif _,err := fmt.Sscan(cap, &plan.LogCapBytes); err != nil { return AttemptReport{}, err }
\t}
'''
assert capline in s;s=s.replace(capline,small+capline)
(w/'attempt.go.txt').write_text(s)
(w/'overlay.json').write_text(json.dumps({'Replace':{str(p):str(w/'attempt.go.txt')}}))
PY
GOMAXPROCS=2 GOFLAGS=-p=2 go build -overlay "$w/overlay.json" -o "$w/capture-agent" ./cmd/flame-agent
export SOL_CAPTURE_AGENT="$w/capture-agent"
cp agent_work/adversarial/sol/{cluster.py,host_runs.py} "$w/"
exec python3 "$w/cluster.py" "${1:-s6-follow}"
