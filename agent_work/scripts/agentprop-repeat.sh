#!/usr/bin/env bash
# agentprop-repeat.sh — run the agent property alone, N independent times, and count.
#
# Usage: agent_work/scripts/agentprop-repeat.sh [--tree DIR] [--overlay FILE.json]
#            [--run REGEX] [--seed N] [--hold K] RUNS OUTDIR
#        agent_work/scripts/agentprop-repeat.sh [--run REGEX] --judge RC LOG
#
# Each run is `go test ./internal/agentprop/ -run REGEX -rapid.nofailfile` (so no run
# replays another's failure file and each draws its own cases, unless --seed pins them),
# taken under the host-wide gate lock, so it never runs beside a gate. The lock is taken
# for K runs at a time (--hold, default 1) and released between holds, so a queued gate
# gets its turn: with gates queued all day, one run per hold means one run per gate
# (about nine minutes each); five per hold keeps the lock about as long as a gate does.
# Writes OUTDIR/run-K.log and OUTDIR/summary.txt (one line per run: exit status, the
# MODEL COVERAGE lines, the first failure line and its seed), then `VERDICT: PASS (N/N)`
# or `VERDICT: FAIL (k of N runs)`. A run passes only on evidence that the test ran and
# passed, never on go test's exit status alone (`go test` exits 0 when -run or -skip left
# no test to run): the default whole-property run must print the property's own PASS line
# and its coverage line `MODEL COVERAGE TestAgentAgainstControlPlane: N/N` with both
# numbers equal; a run narrowed with --run must print a top-level `--- PASS:` line, and
# full coverage if it prints a numeric coverage line at all. A --run that names a subtest
# (`^Test$/^group$`) must also print the PASS line of a subtest it selects, and no run may
# print go test's "no tests to run": with a group selector that matches nothing Go still
# runs the parent test, which passes having run nothing ("not judged (0 of 3 groups ran)";
# Astra's confirm review of n5-flake, finding 3). The summary line says why a run was BAD. `--judge RC LOG` applies that verdict to an existing log and go test exit
# status without running anything (gate-selftest.sh feeds it canned logs; combine with
# --run to judge a narrowed run). --tree runs another checkout (a scratch
# worktree of the base shows what the code before a change did); --overlay passes a
# `go test -overlay` file (a forcing change planted without editing the tree). Needs the
# compose Postgres (`make deps-up`). Run it detached with an exit file, and do not edit
# it while it runs: a run takes 60 to 80 s once it has the lock.
set -u
TREE=$(git rev-parse --show-toplevel) || exit 2
PROP=TestAgentAgainstControlPlane
WHOLE="^$PROP\$"
RUN=$WHOLE
OVERLAY="" SEED="" HOLD=1 JUDGE=""
while [ $# -gt 0 ]; do
  case $1 in
    --tree) TREE=$2; shift 2 ;;
    --overlay) OVERLAY=$2; shift 2 ;;
    --run) RUN=$2; shift 2 ;;
    --seed) SEED=$2; shift 2 ;;
    --hold) HOLD=$2; shift 2 ;;
    --judge) JUDGE=1; shift ;;
    *) break ;;
  esac
done
# passed_selected LOG: did a subtest that $RUN selects print a PASS line? go test matches
# each /-separated element of -run against the same level of the test's name; so does this
# (with grep -E, which reads the selectors used here as Go does).
passed_selected() {
  local name pat i ok
  local -a pats names
  IFS=/ read -r -a pats <<<"$RUN"
  while read -r name; do
    IFS=/ read -r -a names <<<"$name"
    [ "${#names[@]}" -ge "${#pats[@]}" ] || continue
    ok=1
    for i in "${!pats[@]}"; do
      grep -qE -- "${pats[$i]}" <<<"${names[$i]}" || { ok=0; break; }
    done
    [ $ok = 1 ] && return 0
  done < <(sed -n 's/^ *--- PASS: \([^ ]*\) .*/\1/p' "$1")
  return 1
}
# judge RC LOG: is this log, with this go test exit status, a run that passed? Sets WHY
# when it is not.
judge() {
  local rc=$1 log=$2 n
  WHY=""
  [ "$rc" -eq 0 ] || { WHY="go test exited $rc"; return 1; }
  if grep -q -- '^--- FAIL: \|^FAIL' "$log"; then WHY="a FAIL line with exit 0"; return 1; fi
  n=$(sed -n "s#^MODEL COVERAGE $PROP: \([0-9][0-9]*/[0-9][0-9]*\)\$#\1#p" "$log" | head -1)
  if [ "$RUN" = "$WHOLE" ]; then
    grep -q -- "^--- PASS: $PROP " "$log" || { WHY="no PASS line for $PROP (did it run?)"; return 1; }
    [ -n "$n" ] || { WHY="no numeric coverage verdict for $PROP"; return 1; }
  else
    grep -q -- '^--- PASS: ' "$log" || { WHY="no test passed (did -run $RUN select one?)"; return 1; }
    if grep -q -- 'no tests to run' "$log"; then WHY="go test says no tests to run (did -run $RUN select one?)"; return 1; fi
    case $RUN in */*) passed_selected "$log" || { WHY="no subtest selected by -run $RUN passed (did it select one?)"; return 1; } ;; esac
  fi
  if [ -n "$n" ] && [ "${n%/*}" != "${n#*/}" ]; then WHY="coverage $n"; return 1; fi
  return 0
}
if [ -n "$JUDGE" ]; then
  [ $# -eq 2 ] || { sed -n '4,6p' "$0" >&2; exit 2; }
  if judge "$1" "$2"; then echo "ok"; exit 0; else echo "BAD ($WHY)"; exit 1; fi
fi
[ $# -eq 2 ] || { sed -n '4,6p' "$0" >&2; exit 2; }
RUNS=$1 OUT=$2
mkdir -p "$OUT" || exit 2
OUT=$(cd "$OUT" && pwd)
cd "$TREE" || exit 2
PGPORT=${FLAME_PG_PORT:-25432}
export FLAME_TEST_INT=1 \
  FLAME_TEST_PG_URL="postgres://flame:flame-dev@127.0.0.1:$PGPORT/flame?sslmode=disable"
: > "$OUT/summary.txt"
echo "tree $TREE at $(git rev-parse --short HEAD) run=$RUN overlay=${OVERLAY:-none} seed=${SEED:-drawn}" | tee -a "$OUT/summary.txt"
# one_run K: run K, its log, its summary line. Exit 0 when the run was good.
one_run() {
  local k=$1 log="$OUT/run-$1.log" rc cov ok first seed
  # Package first, then -run, then rapid's flags (go test hands everything after a flag
  # it does not know to the test binary).
  set -- ./internal/agentprop/ -run "$RUN" -rapid.nofailfile
  [ -z "$SEED" ] || set -- "$@" "-rapid.seed=$SEED"
  {
    echo "started $(date -u +%FT%TZ) load $(cut -d' ' -f1-3 /proc/loadavg)"
    go test ${OVERLAY:+-overlay "$OVERLAY"} -count=1 -v -timeout 30m "$@"
  } > "$log" 2>&1
  rc=$?
  cov=$(grep -- '^MODEL COVERAGE' "$log" | tr '\n' ';')
  ok=1
  judge "$rc" "$log" || ok=0
  first=$(grep -m1 -E '\[rapid\] failed|^\s+--- FAIL|^panic' "$log" | sed 's/^ *//' | cut -c1-300)
  seed=$(grep -m1 -o -- '-rapid.seed=[0-9]*' "$log")
  echo "run $k rc=$rc $([ $ok = 1 ] && echo ok || echo "BAD ($WHY)") $(sed -n 1p "$log") | $cov ${first:+| $first} ${seed:+| $seed}" | tee -a "$OUT/summary.txt"
  [ $ok = 1 ]
}
bad=0
k=1
while [ "$k" -le "$RUNS" ]; do
  last=$((k + HOLD - 1)); [ "$last" -le "$RUNS" ] || last=$RUNS
  # One hold of the gate lock for runs k..last; the count of bad runs comes back as the
  # subshell's exit status.
  (
    flock 9
    b=0
    for j in $(seq "$k" "$last"); do one_run "$j" 9>&- || b=$((b + 1)); done
    exit $b
  ) 9>/run/lock/flamethrower-gate.lock
  bad=$((bad + $?))
  k=$((last + 1))
done
if [ $bad -eq 0 ]; then
  echo "VERDICT: PASS ($RUNS/$RUNS)" | tee -a "$OUT/summary.txt"
else
  echo "VERDICT: FAIL ($bad of $RUNS runs)" | tee -a "$OUT/summary.txt"; exit 1
fi
