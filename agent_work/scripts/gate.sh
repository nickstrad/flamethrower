#!/usr/bin/env bash
# gate.sh — the standard gate (CODING-APPROACH.md section 9). Must exit 0 before handoff.
#
# Usage: agent_work/scripts/gate.sh <base-ref>
# Env: GATE_SKIP_INT=1 skips `make test-int` (reported as PENDING, the gate then fails
#      unless GATE_ALLOW_PENDING=1).
# Takes the host-wide lock /run/lock/flamethrower-gate.lock for its heavy parts so two
# gates in different worktrees queue instead of colliding on vm-1's four vCPUs.
# A failing integration, seed or restart test has its output printed (gate_show_failures),
# and a gate that fails keeps its full test logs under
# ${GATE_KEEP_DIR:-/tmp/flamethrower-gate-failed}/<UTC time>-<commit>/ and prints the path.
set -u
cd "$(git rev-parse --show-toplevel)" || exit 2
[ $# -eq 1 ] || { echo "usage: $0 <base-ref>" >&2; exit 2; }
BASE=$1
. agent_work/scripts/gate-checks.sh
FAIL=0
PENDING=""
step() { echo "== gate: $*"; }
bad() { echo "GATE FAIL: $*"; FAIL=1; }

TMPB=$(mktemp -d /tmp/flamethrower-gate.XXXXXX)
trap 'rm -rf "$TMPB"' EXIT
# keep_logs: called once, when the gate has failed, before the scratch directory goes.
keep_logs() {
  ls "$TMPB"/*.log >/dev/null 2>&1 || return 0
  local d
  d=${GATE_KEEP_DIR:-/tmp/flamethrower-gate-failed}/$(date -u +%Y%m%dT%H%M%SZ)-$(git rev-parse --short HEAD)
  mkdir -p "$d" && cp "$TMPB"/*.log "$d"/ && echo "gate: full test logs kept in $d"
}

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
  # What each failing test said: without it a failure costs a second run to read.
  [ $rc -eq 0 ] || { gate_show_failures "$TMPB/test-int.log"; bad "make test-int"; }
  # A required group that skipped is a failure (CODING-APPROACH.md section 8.2): every
  # skipped test must match agent_work/scripts/gate-skip-allowlist.txt.
  gate_skip_check "$TMPB/test-int.log" agent_work/scripts/gate-skip-allowlist.txt \
    || bad "$GATE_SKIPS_BAD integration tests skipped outside gate-skip-allowlist.txt"
  gate_ran_tests "$TMPB/test-int.log" || bad "test-int ran no tests"
  step "model coverage (a property that never reached a region is not a pass)"
  # Each model property prints "MODEL COVERAGE <test>: <reached>/<required>" and fails
  # itself when a required event was never reached (model_coverage_int_test.go; the agent
  # property's list is internal/agentprop/coverage_test.go).
  for t in TestModelControlPlane TestModelControlPlane_Disruptions TestAgentAgainstControlPlane; do
    gate_model_coverage "$TMPB/test-int.log" "$t" || bad "model coverage: $t reached ${GATE_COVERAGE:-nothing}"
  done
  step "pinned regression seeds"
  # Seeds that once failed, rerun on the generator that found them (the named test
  # TestRebuildAndGCProperty_I10_I14_Seed9700381385910583831 replays the same case; the
  # agent property's seed 13808450454844790303 replays its drain group). The Makefile
  # target holds the seeds, GATE_SEED_TESTS in gate-checks.sh the tests that must pass.
  make -s test-seeds > "$TMPB/seeds.log" 2>&1 && gate_seed_check "$TMPB/seeds.log" \
    || { gate_seed_check "$TMPB/seeds.log"; gate_show_failures "$TMPB/seeds.log"; tail -5 "$TMPB/seeds.log"
         bad "make test-seeds (a pinned regression seed failed or did not run)"; }
  step "SeaweedFS restart contract (make test-s3-restart)"
  make -s test-s3-restart > "$TMPB/s3-restart.log" 2>&1 \
    || { gate_show_failures "$TMPB/s3-restart.log"; tail -5 "$TMPB/s3-restart.log"; bad "test-s3-restart"; }
  gate_restart_check "$TMPB/s3-restart.log" && grep -E 'restart' "$TMPB/s3-restart.log" | head -3 \
    || bad "TestS3WriteSurvivesRestart did not run and pass"
  # The restart leaves SeaweedFS starting up; later steps and demos need it answering.
  docker compose up -d --wait >/dev/null 2>&1 || bad "compose up after the restart"
fi
step "import boundaries"
agent_work/scripts/check-imports.sh || bad "check-imports"
step "C4 diagrams match their tables and the code (docs/diagram/, AGENTS.md section 5)"
agent_work/scripts/check-diagrams.py || bad "check-diagrams"
step "sqlc regenerate and diff"
if [ -f internal/pgstore/sqlc.yaml ]; then
  make -s sqlc || bad "sqlc generate"
  git diff --quiet -- internal/pgstore || bad "sqlc output differs from the committed files"
fi
step "static builds (linux/amd64; the platform is x86_64 only, PLAN.md D26)"
for c in flame flamed flame-agent flame-init; do
  CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o "$TMPB/$c-amd64" ./cmd/$c || bad "build $c linux/amd64"
done
step "git diff --check"
git diff --check "$BASE" || bad "whitespace"
step "gate self-test (the gate's checks reject what they must)"
agent_work/scripts/gate-selftest.sh > "$TMPB/selftest.log" 2>&1 || { cat "$TMPB/selftest.log"; bad "gate-selftest"; }
tail -1 "$TMPB/selftest.log"
step "agent_work"
agent_work/scripts/check-agent-work.sh "$BASE" || bad "check-agent-work"

if [ $FAIL -ne 0 ]; then keep_logs; echo "GATE: FAIL"; exit 1; fi
if [ -n "$PENDING" ]; then
  echo "GATE: PENDING ($PENDING)"
  [ "${GATE_ALLOW_PENDING:-}" = 1 ] && exit 0 || exit 1
fi
echo "GATE: PASS"
