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
  out=$(make -s test-int 2>&1); rc=$?
  echo "$out" | tail -40
  [ $rc -eq 0 ] || bad "make test-int"
  skipped=$(echo "$out" | grep -c -- '--- SKIP' || true)
  echo "gate: integration tests skipped: $skipped"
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
