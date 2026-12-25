#!/usr/bin/env bash
# mutate.sh — run go test against one textual mutation of one source file, without
# touching the tree: the mutant is written under a scratch directory and passed to
# `go test -overlay`. Prints "MUTANT CAUGHT" when the tests fail (exit 0) and
# "MUTANT SURVIVED" when they pass (exit 1). Other worktrees and the checkout are untouched.
#
# Usage: agent_work/scripts/mutate.sh FILE OLD NEW [go test args...]
#   FILE  repo-relative Go file; OLD must occur in it exactly once; NEW replaces it.
#   e.g.  agent_work/scripts/mutate.sh internal/imagebuild/stage.go \
#           'if !LinkConfined(name, target) {' 'if false {' ./internal/imagebuild/ -run Hostile
set -euo pipefail
cd "$(git rev-parse --show-toplevel)"
[ $# -ge 3 ] || { sed -n '2,12p' "$0"; exit 2; }
file=$1 old=$2 new=$3; shift 3
scratch=$(mktemp -d /tmp/flamethrower-mutate.XXXXXX)
python3 - "$file" "$old" "$new" "$scratch/mutant.go" <<'PY'
import sys
src, old, new, dst = sys.argv[1:]
s = open(src).read()
n = s.count(old)
if n != 1:
    sys.exit(f"mutate.sh: OLD occurs {n} times in {src}, want 1")
open(dst, "w").write(s.replace(old, new))
PY
printf '{"Replace":{"%s":"%s"}}\n' "$PWD/$file" "$scratch/mutant.go" > "$scratch/overlay.json"
# rapid writes a failfile under testdata/rapid/ when the mutant is caught: a later run
# would replay it. Remove the ones this run created.
find . -path '*/testdata/rapid/*' -name '*.fail' 2>/dev/null | sort > "$scratch/before"
trap 'find . -path "*/testdata/rapid/*" -name "*.fail" 2>/dev/null | sort | comm -13 "$scratch/before" - | xargs -r rm -f; find . -path "*/testdata/rapid/*" -type d -empty -delete 2>/dev/null; find . -path "*/testdata" -type d -empty -delete 2>/dev/null; rm -rf "$scratch"' EXIT
if go test -count=1 -overlay "$scratch/overlay.json" "$@" > "$scratch/out.txt" 2>&1; then
  tail -3 "$scratch/out.txt"; echo "MUTANT SURVIVED: $file: $old -> $new"; exit 1
fi
grep -m3 -E -- '--- FAIL|panic|cannot|undefined' "$scratch/out.txt" || tail -3 "$scratch/out.txt"
echo "MUTANT CAUGHT: $file: $old -> $new"
