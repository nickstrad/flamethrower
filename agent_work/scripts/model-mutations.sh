#!/usr/bin/env bash
# model-mutations.sh — plant a named mutation, run the test that should catch it, restore.
#
# Usage: agent_work/scripts/model-mutations.sh [--tree DIR] [--run REGEX] [--checks N] [--repeat K] NAME...
#        agent_work/scripts/model-mutations.sh --list
# Prints each run's first failure line, then "CAUGHT <name> (k/K runs)" or "SURVIVED <name>".
# Exit 0 when every named mutation was caught. --tree runs it in another checkout (e.g. a
# worktree of main, to show the old property missed it); --run overrides the test regex;
# --repeat K runs each mutation's test K times in a row with the plant in place and counts
# it caught only if every run failed. The agent mutations (a2-selffence and after) run
# TestAgentAgainstControlPlane in internal/agentprop. Needs the integration env (make
# test-int's INT_ENV; sourced from the Makefile). The source file is restored from a copy
# on exit, whatever happens. MUTATION_LOGS=DIR keeps each run's test log as DIR/NAME.K.log.
set -u
TREE=$(git rev-parse --show-toplevel)
RUN=""; CHECKS=""; REPEAT=1
case "${1:-}" in --list) sed -n 's/^  \([a-z0-9-]*\))  *# \(.*\)/\1: \2/p' "$0"; exit 0;; esac
while [ $# -gt 0 ]; do
  case $1 in
    --tree) TREE=$2; shift 2;; --run) RUN=$2; shift 2;; --checks) CHECKS=$2; shift 2;; --repeat) REPEAT=$2; shift 2;;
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
TESTDATA="internal/control/testdata internal/agentprop/testdata"
# shellcheck disable=SC2086
before=$(git status --porcelain --untracked-files=all -- $TESTDATA)
restore() {
  [ -n "$FILE" ] && [ -f "$SCR/orig" ] && cp "$SCR/orig" "$FILE"; FILE=""
  # shellcheck disable=SC2086
  git status --porcelain --untracked-files=all -- $TESTDATA | while read -r st f; do
    [ "$st" = "??" ] && ! grep -qF -- "$f" <<<"$before" && rm -f -- "$f"
  done
  # shellcheck disable=SC2086
  find $TESTDATA -type d -empty -delete 2>/dev/null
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
  test_re='^TestModelControlPlane_Disruptions$'; pkg=./internal/control/
  agent() { test_re='^TestAgentAgainstControlPlane$'; pkg=./internal/agentprop/; }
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
  a2-selffence)  # the self-fence watch never fences (Fable review a2 reverted)
    agent; plant internal/agent/node.go $'\t\tcase since <= n.cfg.SelfFence:\n' $'\t\tcase true:\n' ;;
  selffence-wallclock)  # the self-fence watch reads the wall clock instead of the node's Clock
    agent; plant internal/agent/node.go $'\t\tsince := n.clk.Now().Sub(n.lastAccepted)\n' $'\t\tsince := time.Since(n.lastAccepted)\n' ;;
  drain-ignored)  # the agent never acts on the drain flamed reports (review finding 3 reverted)
    agent; plant internal/agent/node.go $'\tif resp.Draining && !n.draining {' $'\tif false && resp.Draining && !n.draining {' ;;
  stage-wallclock)  # the stage budget runs on the wall clock (strengthening review finding 2 reverted)
    agent; plant internal/agent/node.go 'budgetContext(ctx, n.clk, g.StageBudget)' 'context.WithTimeout(ctx, g.StageBudget)' ;;
  collect-wallclock)  # the collect budget runs on the wall clock (strengthening review finding 2 reverted)
    agent; plant internal/agent/node.go 'budgetContext(ctx, n.clk, g.CollectBudget)' 'context.WithTimeout(ctx, g.CollectBudget)' ;;
  abandoned-success-wins)  # an ABANDONED attempt's late success is eligible (section 2.3 says never)
    test_re='^TestCancelVersusLateSuccessOrders$'
    plant internal/pgstore/membership.go 'st != domain.AttemptRunning && st != domain.AttemptLost) {' \
      'st != domain.AttemptRunning && st != domain.AttemptLost && st != domain.AttemptAbandoned) {' ;;
  lost-success-ineligible)  # a LOST attempt's late success is never eligible (D11 reverted)
    test_re='^TestCancelVersusLateSuccessOrders$'
    plant internal/pgstore/membership.go 'st != domain.AttemptRunning && st != domain.AttemptLost) {' 'st != domain.AttemptRunning) {' ;;
  takeover-skips-loss)  # Register with supersedes marks the old session's attempts LOST but never runs the loss path
    test_re='^TestDelayedClaimAfterTakeover$'
    plant internal/control/membership.go $'\tfor _, a := range lost {\n\t\tif err := s.settleLost(ctx, a); err != nil {\n\t\t\ts.log.Warn("loss path after takeover"' \
      $'\tfor _, a := range lost[:0] {\n\t\tif err := s.settleLost(ctx, a); err != nil {\n\t\t\ts.log.Warn("loss path after takeover"' ;;
  blob-key-extra-component)  # ParseKey accepts a blob key with components after the digest
    test_re='^TestKeyComponentEditsAreRefusedProperty$'; pkg=./internal/domain/
    plant internal/domain/keys.go 'if len(parts) != 4 || parts[1] != "sha256"' 'if len(parts) < 4 || parts[1] != "sha256"' ;;
  log-seq-sign)  # ParseKey accepts a '+' in a log segment number
    test_re='^TestLogSegmentNames$'; pkg=./internal/domain/
    plant internal/domain/keys.go "if digits[i] < '0' || digits[i] > '9' {" "if (digits[i] < '0' || digits[i] > '9') && digits[i] != '+' {" ;;
  drive-needs-padding)  # ReadDrive demands the zero padding after the payload, not just the logical end
    test_re='^TestDriveLogicalEndProperty$'; pkg=./internal/guestio/
    plant internal/guestio/drive.go 'if rec.PayloadLen > uint64(deviceSize-BlockSize) || rec.PayloadLen > math.MaxInt {' \
      'if uint64(DriveSizeFor(int64(rec.PayloadLen))) > uint64(deviceSize) || rec.PayloadLen > math.MaxInt {' ;;
  heartbeat-locks-attempt-first)  # Heartbeat takes no job lock before its attempt writes (D29 reverted)
    test_re='^TestHeartbeatQueuesBehindTheJobLock_D29$'
    plant internal/pgstore/membership.go $'\t\t\tif len(named) > 0 {' $'\t\t\tif false && len(named) > 0 {' ;;
  node-lock-for-update)  # the node row lock is FOR UPDATE, so an attempt's foreign-key check waits on it (job, then node)
    test_re='^TestHeartbeatQueuesBehindTheJobLock_D29$'
    plant internal/pgstore/db/queries.sql.go 'WHERE node_id = $1 FOR NO KEY UPDATE' 'WHERE node_id = $1 FOR UPDATE' ;;
  release-ignores-lease)  # Release abandons an attempt whatever its lease says (D28 reverted)
    test_re='^TestModelControlPlane$'
    plant internal/pgstore/db/queries.sql.go $'  AND lease_expires_at > $3::timestamptz\nRETURNING' $'  AND ($3::timestamptz IS NOT NULL)\nRETURNING' ;;
  drain-of-lost-forgotten)  # a drain of a LOST node is answered and forgotten (D27 reverted)
    test_re='^TestModelControlPlane$'
    plant internal/pgstore/membership.go $'\t\t\tpending = true\n\t\t\treturn q.RequestDrain(ctx, n.NodeID)' $'\t\t\tpending = true\n\t\t\treturn nil' ;;
  tx-default-isolation)  # the store's transactions take the connection's default isolation level (review finding 1)
    test_re='^TestHeartbeatQueuesBehindTheJobLock_D29$'
    plant internal/pgstore/pgstore.go 'pgx.TxOptions{IsoLevel: pgx.ReadCommitted}' 'pgx.TxOptions{}' ;;
  complete-counts-stale-read)  # a late failure settled as a loss is counted under the reason it reports (review finding 2)
    test_re='^TestCompleteThatCrossesExpiryCountsALoss_D30$'
    plant internal/pgstore/membership.go $'\t\t\treason, endedAs = "lost", "lost"' $'\t\t\treason = "lost"' ;;
  late-failure-noted-twice)  # NoteLateFailure has no replay marker: a repeated Complete appends the report again (review finding 3)
    test_re='^TestLateFailure'
    plant internal/pgstore/db/queries.sql.go $'WHERE attempt_id = $1 AND state = \'LOST\' AND NOT late_failure_noted' $'WHERE attempt_id = $1 AND state = \'LOST\'' ;;
  drain-dropped-at-vanish)  # a DRAINING node whose session expires loses its drain (D27 as amended, review finding 6)
    test_re='^TestModelControlPlane$'
    plant internal/pgstore/membership.go 'DrainRequested: n.State == string(control.NodeDraining)}' 'DrainRequested: false}' ;;
  takeover-ends-drain)  # a Register that supersedes a DRAINING session starts ACTIVE (D27 as amended, review finding 6)
    test_re='^TestModelControlPlane$'
    plant internal/pgstore/membership.go 'if n.DrainRequested || n.State == string(control.NodeDraining) {' 'if n.DrainRequested {' ;;
  *) echo "unknown mutation $name (see --list)"; rc=2; continue;;
  esac || { echo "SURVIVED $name: could not plant (anchor missing in $TREE)"; rc=1; restore; continue; }
  [ -n "$RUN" ] && test_re=$RUN
  flags=(); [ -n "$CHECKS" ] && flags=(-rapid.checks="$CHECKS")
  caught=0
  for k in $(seq 1 "$REPEAT"); do
    # -rapid.nofailfile: a failing run must not leave a fail file, or the next --repeat run
    # replays that saved case ("failed after 0 tests") instead of drawing its own, and K
    # runs are one draw counted K times (Fable's confirm review, 2026-12-23).
    go test -count=1 -v "$pkg" -run "$test_re" -rapid.nofailfile "${flags[@]}" > "$SCR/log" 2>&1; trc=$?
    [ -n "${MUTATION_LOGS:-}" ] && mkdir -p "$MUTATION_LOGS" && cp "$SCR/log" "$MUTATION_LOGS/$name.$k.log"
    if [ $trc -ne 0 ]; then
      caught=$((caught + 1))
      line=$(grep -E '_test\.go:[0-9]+: |panic:' "$SCR/log" | grep -v -e '\[rapid\]' -e 'what the cases reached' | head -1 | sed 's/^ *//' | cut -c1-300)
      seed=$(grep -m1 -o -- '-rapid.seed=[0-9]*' "$SCR/log")
      echo "  run $k/$REPEAT: caught ($test_re ${seed:-}): ${line:-$(grep -m1 -- '--- FAIL' "$SCR/log")}"
    else
      echo "  run $k/$REPEAT: passed"
    fi
  done
  restore
  if [ "$caught" -eq "$REPEAT" ]; then
    echo "CAUGHT $name ($caught/$REPEAT runs)"
  else
    echo "SURVIVED $name (caught in $caught/$REPEAT runs)"; rc=1
  fi
done
exit $rc
