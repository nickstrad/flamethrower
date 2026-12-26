#!/usr/bin/env bash
# model-margins.sh RUNS OUTDIR [RUN-REGEX] — run the control model properties RUNS times,
# each with its own rapid seed, and tabulate how often every required coverage event was
# reached (the "MODEL MARGINS" line model_coverage_int_test.go prints).
#
# Compiles internal/control's test binary once (into OUTDIR), then runs it RUNS times,
# each run under the host-wide gate lock (so gates interleave with it and none of them
# recreates the shared SeaweedFS under it). One log per run: OUTDIR/run-NNN.log. Ends
# with model-margins.py's table: OUTDIR/margins.txt. Exit 0 when every run passed.
# RUN-REGEX defaults to both model properties. Needs the compose Postgres and SeaweedFS
# (make deps-up). Long: about 2 minutes a run for both properties; run it detached.
# Env: MARGINS_NO_LOCK=1 skips the lock (only when nothing else on the host runs tests).
#      MARGINS_PAR=K runs K runs side by side inside one hold of the lock (default 1): the
#      model properties run on an injected clock, so sharing the CPU slows them but cannot
#      change what they reach, and the lock is held for fewer minutes in all.
#      MARGINS_BIN=FILE runs that test binary instead of building one (to resume a
#      measurement of an earlier commit). Runs whose logs already end in a verdict line
#      are kept, so rerunning with the same OUTDIR resumes; a partial log is redone.
set -u
runs=${1:?usage: model-margins.sh RUNS OUTDIR [RUN-REGEX]}
out=${2:?usage: model-margins.sh RUNS OUTDIR [RUN-REGEX]}
re=${3:-'^(TestModelControlPlane|TestModelControlPlane_Disruptions)$'}
root=$(git -C "$(dirname "$0")" rev-parse --show-toplevel) || exit 2
mkdir -p "$out"
out=$(cd "$out" && pwd)
bin="$out/control.test"
if [ -n "${MARGINS_BIN:-}" ]; then
  [ "$MARGINS_BIN" -ef "$bin" ] || cp "$MARGINS_BIN" "$bin"
elif [ ! -x "$bin" ]; then
  (cd "$root" && go test -c -o "$bin" ./internal/control/) || { echo "model-margins: build failed"; exit 2; }
else
  echo "model-margins: reusing $bin (delete it to rebuild)"
fi
par=${MARGINS_PAR:-1}
export FLAME_TEST_INT=1 \
  FLAME_TEST_PG_URL='postgres://flame:flame-dev@127.0.0.1:25432/flame?sslmode=disable' \
  FLAME_TEST_S3_ENDPOINT=http://127.0.0.1:28333 FLAME_TEST_S3_ACCESS_KEY=flamed \
  FLAME_TEST_S3_SECRET_KEY=flamed-dev-secret FLAME_TEST_S3_BUCKET=flamethrower-test
# one RUN: run-NNN.log, finished when it holds go test's final PASS or FAIL line.
done_run() { grep -qE '^(PASS|FAIL)$' "$1" 2>/dev/null; }
one() {
  (cd "$root/internal/control" && "$bin" -test.count=1 -test.v -test.timeout 30m -test.run "$re") > "$out/run-$1.log" 2>&1
}
export -f one; export root bin re out
todo=()
for i in $(seq -f %03g 1 "$runs"); do done_run "$out/run-$i.log" || todo+=("$i"); done
while [ ${#todo[@]} -gt 0 ]; do
  batch=("${todo[@]:0:$par}"); todo=("${todo[@]:$par}")
  cmd='for i in "$@"; do one "$i" & done; wait'
  if [ -n "${MARGINS_NO_LOCK:-}" ]; then
    bash -c "$cmd" _ "${batch[@]}"
  else
    flock /run/lock/flamethrower-gate.lock bash -c "$cmd" _ "${batch[@]}"
  fi
  for i in "${batch[@]}"; do
    echo "run $i $(tail -1 "$out/run-$i.log") $(grep -h '^MODEL COVERAGE .*: [0-9]*/[0-9]*$' "$out/run-$i.log" | tr '\n' ' ')"
  done
done
fails=0
for i in $(seq -f %03g 1 "$runs"); do [ "$(tail -1 "$out/run-$i.log")" = PASS ] || fails=$((fails + 1)); done
python3 "$(dirname "$0")/model-margins.py" "$out"/run-*.log | tee "$out/margins.txt"
echo "model-margins: $runs runs, $fails failed"
[ $fails -eq 0 ]
