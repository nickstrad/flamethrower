#!/usr/bin/env bash
# gate.sh — the standard gate (CODING-APPROACH.md section 9). Must exit 0 before handoff.
#
# Usage: agent_work/scripts/gate.sh <base-ref>
# Env: GATE_SKIP_INT=1 skips `make test-int` (reported as PENDING, the gate then fails
#      unless GATE_ALLOW_PENDING=1).
# Takes the host-wide lock /run/lock/flamethrower-gate.lock for its heavy parts so two
# gates in different worktrees queue instead of colliding on vm-1's four vCPUs.
set -u
cd "$(git rev-parse --show-toplevel)" || exit 2
[ $# -eq 1 ] || { echo "usage: $0 <base-ref>" >&2; exit 2; }
BASE=$1
FAIL=0
PENDING=""
step() { echo "== gate: $*"; }
bad() { echo "GATE FAIL: $*"; FAIL=1; }

TMPB=$(mktemp -d /tmp/flamethrower-gate.XXXXXX)
trap 'rm -rf "$TMPB"' EXIT

exec 9>/run/lock/flamethrower-gate.lock
step "waiting for the host-wide gate lock"
flock 9

step gofmt
out=$(gofmt -l $(git ls-files '*.go') 2>&1); [ -z "$out" ] || bad "gofmt: $out"
step "go vet"
go vet ./... || bad "go vet"
step "go build"
go build -o "$TMPB/" ./cmd/... || bad "go build"
step "go test (fast budget)"
go test ./... || bad "go test"
step "go test -race (changed packages)"
CHANGED=$(git diff --name-only "$BASE" -- '*.go' | xargs -r -n1 dirname | sort -u | sed 's#^#./#')
if [ -n "$CHANGED" ]; then
  # shellcheck disable=SC2086
  go test -race $(for d in $CHANGED; do [ -d "$d" ] && echo "$d"; done) || bad "go test -race"
fi
step "make test-int"
if [ "${GATE_SKIP_INT:-}" = 1 ]; then
  PENDING="$PENDING test-int"
else
  docker compose up -d --wait >/dev/null 2>&1 || bad "compose up"
  make -s test-int TESTFLAGS=-v > "$TMPB/test-int.log" 2>&1; rc=$?
  grep -E -- '^(ok|FAIL|---|panic)|^\s+--- FAIL' "$TMPB/test-int.log" | grep -v -- '--- PASS' | tail -60
  [ $rc -eq 0 ] || bad "make test-int"
  # A required group that skipped is a failure (CODING-APPROACH.md section 8.2): every
  # skipped test must match agent_work/scripts/gate-skip-allowlist.txt.
  allowed=$(sed -n 's/^\([^#[:space:]][^[:space:]]*\).*/\1/p' agent_work/scripts/gate-skip-allowlist.txt)
  nskip=0; nbad=0
  while read -r name; do
    nskip=$((nskip + 1)); ok=0
    for pat in $allowed; do
      # shellcheck disable=SC2053
      [[ $name == $pat ]] && { ok=1; break; }
    done
    [ $ok = 1 ] || { nbad=$((nbad + 1)); grep -A1 -- "--- SKIP: $name " "$TMPB/test-int.log" | sed 's/^/    /'; }
  done < <(sed -n 's/^ *--- SKIP: \([^ ]*\) .*/\1/p' "$TMPB/test-int.log")
  echo "gate: integration tests skipped: $nskip (not allowlisted: $nbad)"
  [ $nbad = 0 ] || bad "$nbad integration tests skipped outside gate-skip-allowlist.txt"
  [ "$(grep -c -- '^=== RUN' "$TMPB/test-int.log")" -gt 0 ] || bad "test-int ran no tests"
  step "model coverage (a property that never reached a region is not a pass)"
  # Each model property prints "MODEL COVERAGE <test>: <reached>/<required>" and fails
  # itself when a required event was never reached (model_coverage_int_test.go). The
  # gate shows the lines and fails if a profile did not run or reached less than all.
  for t in TestModelControlPlane TestModelControlPlane_Disruptions; do
    line=$(grep -m1 -- "^MODEL COVERAGE $t: [0-9]*/[0-9]*$" "$TMPB/test-int.log")
    echo "  ${line:-MODEL COVERAGE $t: did not run}"
    grep -- "^MODEL COVERAGE $t: never reached" "$TMPB/test-int.log" | sed 's/^/  /'
    n=${line##*: }
    [ -n "$line" ] && [ "${n%/*}" = "${n#*/}" ] || bad "model coverage: $t reached ${n:-nothing}"
  done
  step "pinned regression seeds"
  # Seeds that once failed, rerun on the generator that found them (the named test
  # TestRebuildAndGCProperty_I10_I14_Seed9700381385910583831 replays the same case).
  make -s test-seeds > "$TMPB/seeds.log" 2>&1 && grep -q -- '--- PASS: TestRebuildAndGCProperty_I10_I14 ' "$TMPB/seeds.log" \
    || { tail -20 "$TMPB/seeds.log"; bad "make test-seeds (TestRebuildAndGCProperty_I10_I14 at seed 9700381385910583831)"; }
  step "SeaweedFS restart contract (make test-s3-restart)"
  make -s test-s3-restart > "$TMPB/s3-restart.log" 2>&1 || { tail -20 "$TMPB/s3-restart.log"; bad "test-s3-restart"; }
  grep -q -- '--- PASS: TestS3WriteSurvivesRestart' "$TMPB/s3-restart.log" && grep -E 'restart' "$TMPB/s3-restart.log" | head -3 \
    || bad "TestS3WriteSurvivesRestart did not run and pass"
  # The restart leaves SeaweedFS starting up; later steps and demos need it answering.
  docker compose up -d --wait >/dev/null 2>&1 || bad "compose up after the restart"
fi
step "import boundaries"
agent_work/scripts/check-imports.sh || bad "check-imports"
step "sqlc regenerate and diff"
if [ -f internal/pgstore/sqlc.yaml ]; then
  make -s sqlc || bad "sqlc generate"
  git diff --quiet -- internal/pgstore || bad "sqlc output differs from the committed files"
fi
step "cross builds"
for arch in amd64 arm64; do
  for c in flame flamed flame-agent flame-init; do
    CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -o "$TMPB/$c-$arch" ./cmd/$c || bad "build $c linux/$arch"
  done
done
CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -o "$TMPB/flame-darwin" ./cmd/flame || bad "build flame darwin/arm64"
step "git diff --check"
git diff --check "$BASE" || bad "whitespace"
step "agent_work"
agent_work/scripts/check-agent-work.sh "$BASE" || bad "check-agent-work"

if [ $FAIL -ne 0 ]; then echo "GATE: FAIL"; exit 1; fi
if [ -n "$PENDING" ]; then
  echo "GATE: PENDING ($PENDING)"
  [ "${GATE_ALLOW_PENDING:-}" = 1 ] && exit 0 || exit 1
fi
echo "GATE: PASS"
