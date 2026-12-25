#!/usr/bin/env bash
# agentprop-repeat.sh — run the agent property alone, N independent times, and count.
#
# Usage: agent_work/scripts/agentprop-repeat.sh [--tree DIR] [--overlay FILE.json]
#            [--run REGEX] [--seed N] RUNS OUTDIR
#
# Each run is `go test ./internal/agentprop/ -run REGEX -rapid.nofailfile` (so no run
# replays another's failure file and each draws its own cases, unless --seed pins them),
# taken under the host-wide gate lock one run at a time, so it never runs beside a gate
# and a queued gate gets its turn between runs. Writes OUTDIR/run-K.log and
# OUTDIR/summary.txt (one line per run: exit status, the MODEL COVERAGE lines, the first
# failure line and its seed), then `VERDICT: PASS (N/N)` or `VERDICT: FAIL (k of N)`.
# A run passes only if go test exited 0 and, when the whole test ran, printed full
# coverage (N/N). --tree runs another checkout (a scratch worktree of the base shows what
# the code before a change did); --overlay passes a `go test -overlay` file (a forcing
# change planted without editing the tree). Needs the compose Postgres (`make deps-up`).
# Run it detached with an exit file: twenty runs take about half an hour.
set -u
TREE=$(git rev-parse --show-toplevel) || exit 2
RUN='^TestAgentAgainstControlPlane$'
OVERLAY="" SEED=""
while [ $# -gt 0 ]; do
  case $1 in
    --tree) TREE=$2; shift 2 ;;
    --overlay) OVERLAY=$2; shift 2 ;;
    --run) RUN=$2; shift 2 ;;
    --seed) SEED=$2; shift 2 ;;
    *) break ;;
  esac
done
[ $# -eq 2 ] || { sed -n '2,6p' "$0" >&2; exit 2; }
RUNS=$1 OUT=$2
mkdir -p "$OUT" || exit 2
OUT=$(cd "$OUT" && pwd)
cd "$TREE" || exit 2
PGPORT=${FLAME_PG_PORT:-25432}
export FLAME_TEST_INT=1 \
  FLAME_TEST_PG_URL="postgres://flame:flame-dev@127.0.0.1:$PGPORT/flame?sslmode=disable"
: > "$OUT/summary.txt"
echo "tree $TREE at $(git rev-parse --short HEAD) run=$RUN overlay=${OVERLAY:-none} seed=${SEED:-drawn}" | tee -a "$OUT/summary.txt"
bad=0
for k in $(seq 1 "$RUNS"); do
  log="$OUT/run-$k.log"
  # Package first, then -run, then rapid's flags (go test hands everything after a flag
  # it does not know to the test binary).
  set -- ./internal/agentprop/ -run "$RUN" -rapid.nofailfile
  [ -z "$SEED" ] || set -- "$@" "-rapid.seed=$SEED"
  (
    flock 9
    echo "started $(date -u +%FT%TZ) load $(cut -d' ' -f1-3 /proc/loadavg)"
    go test ${OVERLAY:+-overlay "$OVERLAY"} -count=1 -v -timeout 30m "$@"
  ) 9>/run/lock/flamethrower-gate.lock > "$log" 2>&1
  rc=$?
  cov=$(grep -- '^MODEL COVERAGE' "$log" | tr '\n' ';')
  ok=1
  [ $rc -eq 0 ] || ok=0
  # A whole-test run must print full coverage; a run of one subtest is not judged.
  if grep -q -- '^MODEL COVERAGE [A-Za-z_]*: [0-9]*/[0-9]*$' "$log"; then
    n=$(sed -n 's#^MODEL COVERAGE [A-Za-z_]*: \([0-9]*/[0-9]*\)$#\1#p' "$log" | head -1)
    [ "${n%/*}" = "${n#*/}" ] || ok=0
  fi
  first=$(grep -m1 -E '\[rapid\] failed|^\s+--- FAIL|^panic' "$log" | sed 's/^ *//' | cut -c1-300)
  seed=$(grep -m1 -o -- '-rapid.seed=[0-9]*' "$log")
  [ $ok = 1 ] || bad=$((bad + 1))
  echo "run $k rc=$rc $([ $ok = 1 ] && echo ok || echo BAD) $(sed -n 1p "$log") | $cov ${first:+| $first} ${seed:+| $seed}" | tee -a "$OUT/summary.txt"
done
if [ $bad -eq 0 ]; then
  echo "VERDICT: PASS ($RUNS/$RUNS)" | tee -a "$OUT/summary.txt"
else
  echo "VERDICT: FAIL ($bad of $RUNS runs)" | tee -a "$OUT/summary.txt"; exit 1
fi
