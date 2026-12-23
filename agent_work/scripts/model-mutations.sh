#!/usr/bin/env bash
# model-mutations.sh — plant a named mutation, run the test that should catch it, restore.
#
# Usage: agent_work/scripts/model-mutations.sh [--tree DIR] [--run REGEX] [--checks N] NAME...
#        agent_work/scripts/model-mutations.sh --list
# Prints one line per mutation: "CAUGHT <name>: <first failure line>" or "SURVIVED <name>".
# Exit 0 when every named mutation was caught. --tree runs it in another checkout (e.g. a
# worktree of main, to show the old property missed it); --run overrides the test
# regex. Needs the integration env (make test-int's INT_ENV; sourced from the Makefile).
# The source file is restored from a copy on exit, whatever happens.
set -u
TREE=$(git rev-parse --show-toplevel)
RUN=""; CHECKS=""
case "${1:-}" in --list) sed -n 's/^  \([a-z0-9-]*\))  *# \(.*\)/\1: \2/p' "$0"; exit 0;; esac
while [ $# -gt 0 ]; do
  case $1 in
    --tree) TREE=$2; shift 2;; --run) RUN=$2; shift 2;; --checks) CHECKS=$2; shift 2;;
    *) break;;
  esac
done
[ $# -ge 1 ] || { echo "usage: $0 [--tree DIR] [--run REGEX] [--checks N] NAME... | --list" >&2; exit 2; }
cd "$TREE" || exit 2
PG_PORT=$(sed -n 's/^FLAME_PG_PORT ?= //p' Makefile); S3_PORT=$(sed -n 's/^FLAME_S3_PORT ?= //p' Makefile)
export FLAME_TEST_INT=1 FLAME_TEST_PG_URL="postgres://flame:flame-dev@127.0.0.1:$PG_PORT/flame?sslmode=disable"
SCR=$(mktemp -d /tmp/flamethrower-mutations.XXXXXX)
FILE=""
# rapid saves a failing case under testdata/rapid/; remove the ones this run created.
before=$(git status --porcelain --untracked-files=all -- internal/control/testdata)
restore() {
  [ -n "$FILE" ] && [ -f "$SCR/orig" ] && cp "$SCR/orig" "$FILE"; FILE=""
  git status --porcelain --untracked-files=all -- internal/control/testdata | while read -r st f; do
    [ "$st" = "??" ] && ! grep -qF -- "$f" <<<"$before" && rm -f -- "$f"
  done
  find internal/control/testdata -type d -empty -delete 2>/dev/null
}
trap 'restore; rm -rf "$SCR"' EXIT

# plant FILE OLD NEW: replace the one occurrence of OLD (python literal strings).
plant() {
  FILE=$1; cp "$FILE" "$SCR/orig"
  python3 - "$FILE" "$2" "$3" <<'PY' || return 1
import sys
p, old, new = sys.argv[1], sys.argv[2], sys.argv[3]
s = open(p).read()
if s.count(old) != 1:
    sys.exit(f"mutation anchor found {s.count(old)} times in {p}")
open(p, "w").write(s.replace(old, new))
PY
}

rc=0
for name in "$@"; do
  test_re='^TestModelControlPlane_Disruptions$'
  case $name in
  finding1)  # settleLost charges a LOST success whose output.tar could not be read (review finding 1 reverted)
    plant internal/control/service.go $'\t\tif verr != nil && !outputBad(verr) {' $'\t\tif false && verr != nil && !outputBad(verr) {' ;;
  orphan-sweep)  # the reaper no longer decides RUNNING jobs whose budget is spent (crash after complete.after_charge)
    plant internal/control/service.go $'\tfor _, j := range spent {' $'\tfor _, j := range spent[:0] {' ;;
  spec-lost-reply)  # Submit reads a 412 on spec.json as a conflict without reading the stored spec
    plant internal/control/service.go $'\tif err != nil {\n\t\tcur, _, gerr := s.obj.Get(ctx, key, domain.MaxSpecBytes)' \
      $'\tif err != nil {\n\t\treturn domain.Spec{}, coded(domain.ErrConflict, "job_id_conflict", "mutated")\n\t\tcur, _, gerr := s.obj.Get(ctx, key, domain.MaxSpecBytes)' ;;
  outcome-read-fault)  # readOutcome reads a fault on outcome.json as "no outcome", so a finished attempt is answered no_outcome or charged as lost
    plant internal/control/service.go $'\tif err != nil {\n\t\treturn nil, err\n\t}\n\to, err := domain.DecodeOutcome(b)' $'\tif err != nil {\n\t\treturn nil, nil\n\t}\n\to, err := domain.DecodeOutcome(b)' ;;
  publish-conflict)  # publish fails on a result.json that already exists (a lost reply, or a crash after the write) instead of reading it
    plant internal/control/service.go $'\terr := s.obj.CreateIfAbsent(ctx, key, dec)\n\tif err != nil && !errors.Is(err, domain.ErrConflict) {' $'\terr := s.obj.CreateIfAbsent(ctx, key, dec)\n\tif err != nil {' ;;
  no-scenarios)  # the base profile stops drawing its scenario actions (coverage verdict must fail)
    test_re='^TestModelControlPlane$'
    plant internal/control/model_int_test.go '"late-success": {2, r.lateSuccess}, "dispatch-limit": {1, r.dispatchLimit}, "cancel-running": {1, r.cancelRunning},' \
      '"late-success": {0, r.lateSuccess}, "dispatch-limit": {0, r.dispatchLimit}, "cancel-running": {0, r.cancelRunning},' ;;
  no-crash-draws)  # the disruption profile never draws a crash (coverage verdict must fail)
    test_re='^TestModelControlPlane_Disruptions$'
    plant internal/control/model_disrupt_int_test.go 'rapid.IntRange(0, 1).Draw(t, "disrupt-crash") == 0' 'false' ;;
  *) echo "unknown mutation $name (see --list)"; rc=2; continue;;
  esac || { echo "SURVIVED $name: could not plant (anchor missing in $TREE)"; rc=1; restore; continue; }
  [ -n "$RUN" ] && test_re=$RUN
  flags=(); [ -n "$CHECKS" ] && flags=(-rapid.checks="$CHECKS")
  go test -count=1 -v ./internal/control/ -run "$test_re" "${flags[@]}" > "$SCR/log" 2>&1; trc=$?
  restore
  if [ $trc -ne 0 ]; then
    line=$(grep -m1 -E 'model_[a-z_]*test.go:[0-9]+: (step [0-9]+ \(|coverage)|panic:' "$SCR/log" | sed 's/^ *//' | cut -c1-300)
    seed=$(grep -m1 -o -- '-rapid.seed=[0-9]*' "$SCR/log")
    echo "CAUGHT $name ($test_re ${seed:-}): ${line:-$(grep -m1 -- '--- FAIL' "$SCR/log")}"
  else
    echo "SURVIVED $name ($test_re)"; rc=1
  fi
done
exit $rc
