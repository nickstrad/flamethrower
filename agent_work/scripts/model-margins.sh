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
set -u
runs=${1:?usage: model-margins.sh RUNS OUTDIR [RUN-REGEX]}
out=${2:?usage: model-margins.sh RUNS OUTDIR [RUN-REGEX]}
re=${3:-'^(TestModelControlPlane|TestModelControlPlane_Disruptions)$'}
root=$(git -C "$(dirname "$0")" rev-parse --show-toplevel) || exit 2
mkdir -p "$out"
out=$(cd "$out" && pwd)
bin="$out/control.test"
(cd "$root" && go test -c -o "$bin" ./internal/control/) || { echo "model-margins: build failed"; exit 2; }
export FLAME_TEST_INT=1 \
  FLAME_TEST_PG_URL='postgres://flame:flame-dev@127.0.0.1:25432/flame?sslmode=disable' \
  FLAME_TEST_S3_ENDPOINT=http://127.0.0.1:28333 FLAME_TEST_S3_ACCESS_KEY=flamed \
  FLAME_TEST_S3_SECRET_KEY=flamed-dev-secret FLAME_TEST_S3_BUCKET=flamethrower-test
fails=0
for i in $(seq -f %03g 1 "$runs"); do
  log="$out/run-$i.log"
  if [ -n "${MARGINS_NO_LOCK:-}" ]; then
    (cd "$root/internal/control" && "$bin" -test.count=1 -test.v -test.timeout 30m -test.run "$re") > "$log" 2>&1
  else
    (cd "$root/internal/control" && flock /run/lock/flamethrower-gate.lock \
      "$bin" -test.count=1 -test.v -test.timeout 30m -test.run "$re") > "$log" 2>&1
  fi
  rc=$?
  [ $rc -eq 0 ] || fails=$((fails + 1))
  echo "run $i exit $rc $(grep -h '^MODEL COVERAGE .*: [0-9]*/[0-9]*$' "$log" | tr '\n' ' ')"
done
python3 "$(dirname "$0")/model-margins.py" "$out"/run-*.log | tee "$out/margins.txt"
echo "model-margins: $runs runs, $fails failed"
[ $fails -eq 0 ]
