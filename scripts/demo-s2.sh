#!/usr/bin/env bash
# demo-s2.sh — slice 2 harness: the first distributed job (PLAN.md slice 2).
#
# Compose up; flamed and one flame-agent on vm-1; push the image; submit five jobs, one of
# them failing; print the bucket tree and the rows. Oracle (`flame debug audit`, reading
# Postgres and the bucket directly): every job has result.json; its winner's outcome.json
# matches it; output.tar hashes to the outcome's digest and to the fixture; the row agrees
# with the bucket. Then the object-store contract suite runs against SeaweedFS and prints
# its table (both contract tests must have run and passed, not merely not failed).
# Negative legs: the audit must fail on a wrong fixture digest, a wrong expected state, an
# expected job with no row, and a row whose winner, exit code, reason, decision or
# request hash has been changed. Prints VERDICT: PASS / FAIL.
set -u
. "$(dirname "$0")/lib-demo.sh"
cd "$REPO"
demo_init demo-s2
FAIL=0
echo "== demo-s2: the first distributed job (schema/prefix $RUNID)"
docker compose up -d --wait >/dev/null 2>&1 || { echo "  FAIL compose up"; verdict 1; exit 1; }
bin/flamed migrate >/dev/null || { echo "  FAIL migrate"; verdict 1; exit 1; }
start_flamed || { verdict 1; exit 1; }
start_agent a1 --vcpus 2 --mem-mib 1024
$FLAME image push demo:v1 images/out/x86_64 | sed 's/^/  image /'

# Fixtures: inputs and the expected output trees (payload sha via `flame debug pack-sha`).
printf 'slice two fixture\n' > "$W/a.txt"; head -c 300000 /dev/urandom > "$W/b.bin"
exp() { rm -rf "$W/e"; mkdir -p "$W/e"; "$@"; $FLAME debug pack-sha "$W/e" | cut -d' ' -f1; }
ASUM=$(sha256sum < "$W/a.txt" | cut -d' ' -f1); BSUM=$(sha256sum < "$W/b.bin" | cut -d' ' -f1)
e1() { echo "$ASUM  in/a" > "$W/e/sum.txt"; }
e2() { echo "$BSUM  in/b" > "$W/e/sum.txt"; }
e3() { printf 'one\n' > "$W/e/1.txt"; mkdir -p "$W/e/d"; printf 'two\n' > "$W/e/d/2.txt"; }
e4() { :; }
declare -A SUB
sub() { # NAME EXPECT_STATE EXPECT_SHA ARGS...
  local name=$1 st=$2 sha=$3; shift 3
  local id; id=$($FLAME job submit --json "$@" 2>/dev/null | jq -r .job_id)
  [ -n "$id" ] && [ "$id" != null ] || { echo "  FAIL submit $name"; FAIL=1; return; }
  SUB[$name]=$id; echo "$id $st ${sha:--}" >> "$W/expect"
  printf '  submitted %-10s %s\n' "$name" "$id"
}
sub sum-a  SUCCEEDED "$(exp e1)" --image demo:v1 --input a="$W/a.txt" -- sh -c 'sha256sum in/a > out/sum.txt'
sub sum-b  SUCCEEDED "$(exp e2)" --image demo:v1 --input b="$W/b.bin" -- sh -c 'sha256sum in/b > out/sum.txt'
sub tree   SUCCEEDED "$(exp e3)" --image demo:v1 -- sh -c 'echo one > out/1.txt; mkdir out/d; echo two > out/d/2.txt'
sub empty  SUCCEEDED "$(exp e4)" --image demo:v1 -- true
sub fails  FAILED    ""          --image demo:v1 --max-attempts 2 -- sh -c 'echo failing on purpose; exit 7'

for n in sum-a sum-b tree empty fails; do
  [ -n "${SUB[$n]:-}" ] || continue
  timeout 300 $FLAME job wait "${SUB[$n]}" >/dev/null 2>&1
  printf '  %-10s %s\n' "$n" "$($FLAME job result "${SUB[$n]}" 2>&1 | head -1)"
done
echo "-- flame job logs (fails):"; $FLAME job logs "${SUB[fails]}" 2>&1 | grep -v '^\[ ' | tail -3 | sed 's/^/  | /'
echo "-- flame job result --extract (tree):"
$FLAME job result "${SUB[tree]}" --extract "$W/out-tree" | sed 's/^/  /'; (cd "$W/out-tree" && find . -type f | sort | sed 's/^/    /')
echo "-- bucket tree (prefix $RUNID/):"; $FLAME debug bucket-ls | sed 's/^/  /'
echo "-- rows:"
psql "$FLAME_PG_URL" -qAt -F' | ' -c "select job_id, state, reason, charged, dispatched, executions, coalesce(winner,'-') from $RUNID.jobs order by accepted_at" | sed 's/^/  /'
psql "$FLAME_PG_URL" -qAt -F' | ' -c "select job_id, ordinal, attempt_id, state, coalesce(reason,'-'), coalesce(exit_code::text,'-') from $RUNID.attempts order by job_id, ordinal" | sed 's/^/  /'
echo "-- oracle (flame debug audit, reads Postgres and the bucket directly):"
$FLAME debug audit --expect "$W/expect" || FAIL=1

echo "-- negative legs: the oracle must fail when the fixture or the row is wrong"
ZERO=sha256:$(printf '0%.0s' $(seq 1 64))
awk -v id="${SUB[sum-a]}" -v z="$ZERO" '$1==id{$3=z} {print}' "$W/expect" > "$W/expect-wrong-sha"
expect_fail "a fixture digest that differs from output.tar" "output digest differs" $FLAME debug audit --expect "$W/expect-wrong-sha"
awk -v id="${SUB[fails]}" '$1==id{$2="SUCCEEDED"} {print}' "$W/expect" > "$W/expect-wrong-state"
expect_fail "an expected state the job did not reach" "state FAILED, expected SUCCEEDED" $FLAME debug audit --expect "$W/expect-wrong-state"
{ cat "$W/expect"; echo "$(printf 'a%.0s' $(seq 1 32)) SUCCEEDED -"; } > "$W/expect-missing"
expect_fail "an expected job that has no row" "expected job has no row" $FLAME debug audit --expect "$W/expect-missing"
tamper_audit "a row naming another winner" "${SUB[sum-a]}" winner "'$(printf 'b%.0s' $(seq 1 32))'" "row winner"
tamper_audit "a row with another exit code" "${SUB[fails]}" exit_code 9 "row exit_code"
tamper_audit "a row with another reason" "${SUB[fails]}" reason "'ok'" "row reason"
tamper_audit "a row whose decision differs from result.json" "${SUB[sum-b]}" decision "decision || '\\x20'::bytea" "differ from the recorded decision"
tamper_audit "a row whose request hash differs from spec.json" "${SUB[tree]}" request_sha256 "repeat('c', 64)" "row request_sha256"
$FLAME debug audit --expect "$W/expect" >/dev/null && neg_ok "the audit passes again once every tampered column is restored" || neg_bad "audit fails after restoring the rows"

echo "-- object-store contract suite on SeaweedFS:"
OUT=$(cd "$REPO" && FLAME_TEST_S3_ENDPOINT=$FLAME_S3_ENDPOINT FLAME_TEST_S3_ACCESS_KEY=$FLAME_S3_ACCESS_KEY \
  FLAME_TEST_S3_SECRET_KEY=$FLAME_S3_SECRET_KEY FLAME_TEST_S3_BUCKET=flamethrower-test \
  go test -count=1 -v -run 'TestS3Contract|TestS3ObservedBehaviour' ./internal/objstore/ 2>&1)
echo "$OUT" | grep -E '^ +--- (PASS|FAIL|SKIP): TestS3Contract/' | sed -E 's/^ +--- (PASS|FAIL|SKIP): TestS3Contract\/([^ ]+) \((.*)\)/  \1  \2 (\3)/'
echo "$OUT" | grep -E '^--- (PASS|FAIL|SKIP): TestS3ObservedBehaviour' | sed 's/^--- /  /'
# A renamed or filtered-out test would leave "ok ... [no tests to run]": require both tests
# to have run and passed.
contract_ok() { # OUTPUT
  ! grep -qE -- '--- (FAIL|SKIP)' <<<"$1" && grep -qE '^ok ' <<<"$1" \
    && grep -q -- '^--- PASS: TestS3Contract ' <<<"$1" && grep -q -- '^--- PASS: TestS3ObservedBehaviour ' <<<"$1"
}
contract_ok "$OUT" || { echo "  contract suite: a test failed, skipped or did not run"; FAIL=1; }
contract_ok "ok  github.com/x/objstore 0.01s [no tests to run]" \
  && neg_bad "output with no test run was accepted as the contract suite" \
  || neg_ok "output where no contract test ran is not accepted"
verdict $FAIL
exit $FAIL
