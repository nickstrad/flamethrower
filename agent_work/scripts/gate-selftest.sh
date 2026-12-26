#!/usr/bin/env bash
# gate-selftest.sh — negative legs for the gate's own checks: each check is fed canned
# input it must reject, and canned input it must accept. Runs in about a second; no
# services, no VMs, no gate lock. Usage: agent_work/scripts/gate-selftest.sh
set -u
cd "$(dirname "$0")/../.." || exit 2
REPO=$PWD
. agent_work/scripts/gate-checks.sh
T=$(mktemp -d /tmp/flamethrower-gate-selftest.XXXXXX)
trap 'rm -rf "$T"' EXIT
FAIL=0
# accepts DESC CMD... / rejects DESC PATTERN CMD...
accepts() { local d=$1; shift; if out=$("$@" 2>&1); then echo "  PASS accepts $d"; else echo "  FAIL rejected $d: $out"; FAIL=1; fi; }
rejects() {
  local d=$1 pat=$2 out rc; shift 2
  out=$("$@" 2>&1); rc=$?
  if [ $rc != 0 ] && grep -q -- "$pat" <<<"$out"; then echo "  PASS rejects $d"; else echo "  FAIL did not reject $d (exit $rc): $out"; FAIL=1; fi
}

echo "== gate-selftest: skip allowlist"
ALLOW=agent_work/scripts/gate-skip-allowlist.txt
printf '=== RUN   TestA\n--- PASS: TestA (0.00s)\n    --- SKIP: TestFirecrackerContract/x (0.00s)\n--- SKIP: TestS3WriteSurvivesRestart (0.00s)\n' > "$T/ok.log"
printf '=== RUN   TestA\n--- SKIP: TestSomethingRequired (0.00s)\n    needs a database\n' > "$T/skip.log"
accepts "a log whose skips are all allowlisted" gate_skip_check "$T/ok.log" $ALLOW
rejects "a skip outside the allowlist" 'not allowlisted: 1' gate_skip_check "$T/skip.log" $ALLOW
printf '    --- SKIP: TestModelControlPlane/sub (0.00s)\n' > "$T/sub.log"
rejects "a skipped subtest outside the allowlist" 'not allowlisted: 1' gate_skip_check "$T/sub.log" $ALLOW

echo "== gate-selftest: tests ran"
accepts "a log with a test run" gate_ran_tests "$T/ok.log"
printf 'ok  \tpkg\t0.01s [no tests to run]\n' > "$T/none.log"
rejects "a log where no test ran" '' gate_ran_tests "$T/none.log"

echo "== gate-selftest: pinned seeds"
printf -- '--- PASS: TestRebuildAndGCProperty_I10_I14 (3.10s)\n--- PASS: TestAgentAgainstControlPlane (24.00s)\n    --- PASS: TestAgentAgainstControlPlane/drain (24.00s)\n' > "$T/seed.log"
accepts "every seed test's PASS line" gate_seed_check "$T/seed.log"
rejects "a log with no PASS line for them" 'no PASS line for TestRebuildAndGCProperty_I10_I14$' gate_seed_check "$T/none.log"
printf -- '--- SKIP: TestRebuildAndGCProperty_I10_I14 (0.00s)\n--- PASS: TestRebuildAndGCProperty_I10_I14_Seed1 (1.00s)\n    --- PASS: TestAgentAgainstControlPlane/drain (24.00s)\nok  pkg 1s\n' > "$T/seed-other.log"
rejects "a skip of one beside another test's PASS" 'no PASS line for TestRebuildAndGCProperty_I10_I14$' gate_seed_check "$T/seed-other.log"
printf -- '--- PASS: TestRebuildAndGCProperty_I10_I14 (3.10s)\n--- FAIL: TestAgentAgainstControlPlane (24.00s)\n    --- FAIL: TestAgentAgainstControlPlane/drain (24.00s)\n' > "$T/seed-agent.log"
rejects "the agent property's seed failing" 'no PASS line for TestAgentAgainstControlPlane/drain' gate_seed_check "$T/seed-agent.log"
printf -- '--- PASS: TestRebuildAndGCProperty_I10_I14 (3.10s)\n--- PASS: TestAgentAgainstControlPlane (0.00s)\n' > "$T/seed-nogroup.log"
rejects "the agent property passing without its drain group" 'TestAgentAgainstControlPlane/drain' gate_seed_check "$T/seed-nogroup.log"

echo "== gate-selftest: a failing test's output is shown"
has() { # DESC PATTERN FILE: PATTERN is in FILE
  if grep -q -- "$2" "$3"; then echo "  PASS shows $1"; else echo "  FAIL does not show $1:"; sed 's/^/      /' "$3"; FAIL=1; fi
}
hasnot() {
  if grep -q -- "$2" "$3"; then echo "  FAIL shows $1:"; sed 's/^/      /' "$3"; FAIL=1; else echo "  PASS leaves out $1"; fi
}
{
  printf '=== RUN   TestQuiet\n    a_test.go:3: quiet chatter\n--- PASS: TestQuiet (0.00s)\n'
  printf '=== RUN   TestLeftDown\n=== RUN   TestLeftDown/case\n    b_test.go:9: the dead node keeps attempt directory x\n'
  printf -- '--- FAIL: TestLeftDown (1.00s)\n    --- FAIL: TestLeftDown/case (1.00s)\n'
  printf '=== RUN   TestAfter\n    c_test.go:1: later chatter\n--- PASS: TestAfter (0.00s)\nFAIL\nFAIL\tpkg/a\t1.2s\n'
  printf '=== RUN   TestP1\n=== PAUSE TestP1\n=== RUN   TestP2\n=== PAUSE TestP2\n=== CONT  TestP1\n    p_test.go:1: p1 said this\n'
  printf '=== CONT  TestP2\n    p_test.go:2: p2 said that\n=== NAME  TestP1\n    p_test.go:3: p1 assertion text\n'
  printf -- '--- PASS: TestP2 (0.00s)\n--- FAIL: TestP1 (0.00s)\nFAIL\nFAIL\tpkg/b\t0.1s\n'
  printf '=== RUN   TestBoom\n    d_test.go:1: before the panic\npanic: test timed out after 30m0s\n\ngoroutine 7 [running]:\nmain.boom()\nFAIL\tpkg/c\t1800.0s\n'
  printf '# pkg/d [pkg/d.test]\n./x_test.go:3:1: undefined: nope\nFAIL\tpkg/d [build failed]\n'
  printf '=== RUN   TestFine\n    e_test.go:1: fine chatter\n--- PASS: TestFine (0.00s)\nPASS\nok  \tpkg/e\t0.1s\n'
} > "$T/fail.log"
gate_show_failures "$T/fail.log" > "$T/shown.txt"
has "a failing test's assertion text" 'the dead node keeps attempt directory x' "$T/shown.txt"
has "its failing subtest's result line" '    --- FAIL: TestLeftDown/case' "$T/shown.txt"
has "a failing parallel test's assertion text" 'p1 assertion text' "$T/shown.txt"
has "a panic and its trace" 'main.boom()' "$T/shown.txt"
has "what the test said before the panic" 'before the panic' "$T/shown.txt"
has "a build error" 'undefined: nope' "$T/shown.txt"
hasnot "a passing test's output" 'chatter' "$T/shown.txt"
hasnot "a passing parallel test's output" 'p2 said that' "$T/shown.txt"
{ printf '=== RUN   TestLong\n'; for i in $(seq 1 500); do echo "    l_test.go:1: line $i"; done; printf -- '--- FAIL: TestLong (0.00s)\nFAIL\tpkg/l\t0.1s\n'; } > "$T/long.log"
gate_show_failures "$T/long.log" > "$T/long.txt"
has "the first lines of a long failure" 'line 1$' "$T/long.txt"
has "the last lines of a long failure" 'line 500$' "$T/long.txt"
has "a note of what was left out" 'lines left out' "$T/long.txt"
hasnot "the middle of a long failure" 'line 250$' "$T/long.txt"
# Astra's review of n5-flake, finding 2: a failing subtest's one assertion between long
# passing siblings (50 setup lines before it, 165 audit lines after) fell in the part cut
# out of the middle. The same shape as `go test -v` prints it.
{
  printf '=== RUN   TestIntegration\n=== RUN   TestIntegration/setup\n'
  for i in $(seq 0 49); do echo "    probe_test.go:4: setup $i"; done
  printf '=== RUN   TestIntegration/verify\n    probe_test.go:5: missing stop report for attempt 17\n=== RUN   TestIntegration/audit\n'
  for i in $(seq 0 164); do echo "    probe_test.go:6: audit $i"; done
  printf -- '--- FAIL: TestIntegration (0.00s)\n    --- PASS: TestIntegration/setup (0.00s)\n    --- FAIL: TestIntegration/verify (0.00s)\n    --- PASS: TestIntegration/audit (0.00s)\nFAIL\nFAIL\tpkg/s\t0.1s\n'
} > "$T/subs.log"
gate_show_failures "$T/subs.log" > "$T/subs.txt"
has "a failing subtest's only assertion between long passing siblings" 'missing stop report for attempt 17' "$T/subs.txt"
has "that subtest's result line" '    --- FAIL: TestIntegration/verify' "$T/subs.txt"
has "a note that passing subtests' lines were left out" 'of them from subtests that passed' "$T/subs.txt"
# The limit is on everything but the header, the notes and the result lines of the test
# and its failing subtests, which are always printed.
limited() { grep -vc -e '^---- failing test ' -e ' lines left out' -e '^ *--- FAIL: ' "$1"; }
[ "$(limited "$T/subs.txt")" -le 200 ] && echo "  PASS keeps a long failure with subtests within the limit" || { echo "  FAIL prints $(limited "$T/subs.txt") lines for a limit of 200"; FAIL=1; }
# Astra's confirm review of n5-flake, finding 2: one failing subtest that says one line,
# then 200 passing subtests that say nothing. Their 200 result lines used up the limit and
# the assertion was left out. The same shape as `go test -v` printed it for the review's
# many_test.go (n5-flake-confirm-evidence/many-full.log).
{
  printf '=== RUN   TestMany\n=== RUN   TestMany/verify\n    many_test.go:4: missing stop report for attempt 17\n'
  for i in $(seq 0 199); do echo "=== RUN   TestMany/$i"; done
  printf -- '--- FAIL: TestMany (0.00s)\n    --- FAIL: TestMany/verify (0.00s)\n'
  for i in $(seq 0 199); do echo "    --- PASS: TestMany/$i (0.00s)"; done
  printf 'FAIL\nexit status 1\nFAIL\tpkg/many\t0.019s\n'
} > "$T/many.log"
gate_show_failures "$T/many.log" > "$T/many.txt"
has "a failing subtest's only assertion before 200 passing subtests' result lines" 'missing stop report for attempt 17' "$T/many.txt"
has "that subtest's result line" '    --- FAIL: TestMany/verify' "$T/many.txt"
has "the first and last passing result lines" 'PASS: TestMany/0 \|PASS: TestMany/199 ' "$T/many.txt"
has "a note that passing subtests' lines were left out" 'of them from subtests that passed' "$T/many.txt"
[ "$(limited "$T/many.txt")" -le 200 ] && echo "  PASS keeps 200 passing result lines within the limit" || { echo "  FAIL prints $(limited "$T/many.txt") lines for a limit of 200"; FAIL=1; }
# The failing subtest is itself long, among passing siblings: its own start and end stay,
# the siblings go first.
{
  printf '=== RUN   TestBig\n=== RUN   TestBig/chatty\n'
  for i in $(seq 1 300); do echo "    s_test.go:1: sibling $i"; done
  printf '=== RUN   TestBig/broken\n'
  for i in $(seq 1 400); do echo "    s_test.go:2: broken $i"; done
  printf '=== RUN   TestBig/late\n'
  for i in $(seq 1 300); do echo "    s_test.go:3: late $i"; done
  printf -- '--- FAIL: TestBig (0.00s)\n    --- PASS: TestBig/chatty (0.00s)\n    --- FAIL: TestBig/broken (0.00s)\n    --- PASS: TestBig/late (0.00s)\nFAIL\nFAIL\tpkg/t\t0.1s\n'
} > "$T/big.log"
gate_show_failures "$T/big.log" > "$T/big.txt"
has "the first lines of a long failing subtest" 'broken 1$' "$T/big.txt"
has "the last lines of a long failing subtest" 'broken 400$' "$T/big.txt"
hasnot "a passing sibling's lines when the failing subtest fills the limit" 'sibling 1$\|late 300$' "$T/big.txt"
hasnot "the middle of a long failing subtest" 'broken 200$' "$T/big.txt"
gate_show_failures "$T/ok.log" > "$T/none.txt"
[ -s "$T/none.txt" ] && { echo "  FAIL prints something for a log with no failure"; cat "$T/none.txt"; FAIL=1; } || echo "  PASS prints nothing for a log with no failure"

echo "== gate-selftest: SeaweedFS restart contract"
printf -- '--- PASS: TestS3WriteSurvivesRestart (9.00s)\n' > "$T/restart.log"
accepts "its PASS line" gate_restart_check "$T/restart.log"
rejects "a skip of it" '' gate_restart_check "$T/ok.log"

echo "== gate-selftest: model coverage"
printf 'MODEL COVERAGE TestModelControlPlane: 31/31\nMODEL COVERAGE TestModelControlPlane_Disruptions: 14/15\nMODEL COVERAGE TestModelControlPlane_Disruptions: never reached: disrupt: crash x\n' > "$T/cov.log"
accepts "a profile that reached everything" gate_model_coverage "$T/cov.log" TestModelControlPlane
rejects "a profile that missed an event" 'never reached' gate_model_coverage "$T/cov.log" TestModelControlPlane_Disruptions
rejects "a profile that did not run" 'did not run' gate_model_coverage "$T/none.log" TestModelControlPlane
printf 'MODEL COVERAGE TestModelControlPlane: not judged (the property failed)\n' > "$T/covfail.log"
rejects "a profile that failed" 'did not run' gate_model_coverage "$T/covfail.log" TestModelControlPlane

echo "== gate-selftest: agentprop-repeat.sh counts a run only on evidence that it ran and passed"
# Astra's review of n5-flake, finding 3: with the property skipped, go test exits 0 with
# "[no tests to run]", and the driver counted the run towards its N of N at full coverage.
REPEAT=agent_work/scripts/agentprop-repeat.sh
printf 'testing: warning: no tests to run\nPASS\nok  \tpkg/agentprop\t0.014s [no tests to run]\n' > "$T/rp-none.log"
printf -- '=== RUN   TestAgentAgainstControlPlane\nMODEL COVERAGE TestAgentAgainstControlPlane: 15/15\n--- PASS: TestAgentAgainstControlPlane (60.00s)\n    --- PASS: TestAgentAgainstControlPlane/drain (20.00s)\nPASS\nok  \tpkg/agentprop\t60.1s\n' > "$T/rp-full.log"
sed 's#15/15#14/15#' "$T/rp-full.log" > "$T/rp-miss.log"
sed 's#: 15/15#: not judged (1 of 3 groups ran)#' "$T/rp-full.log" > "$T/rp-group.log"
grep -v '^MODEL COVERAGE' "$T/rp-full.log" > "$T/rp-nocov.log"
printf -- '=== RUN   TestOther\n--- PASS: TestOther (1.00s)\nPASS\nok  \tpkg/agentprop\t1.1s\n' > "$T/rp-other.log"
accepts "a whole-property run at full coverage" $REPEAT --judge 0 "$T/rp-full.log"
rejects "the property skipped (exit 0, no test ran)" 'no PASS line for TestAgentAgainstControlPlane' $REPEAT --judge 0 "$T/rp-none.log"
rejects "a whole-property run with no coverage verdict" 'no numeric coverage verdict' $REPEAT --judge 0 "$T/rp-nocov.log"
rejects "a whole-property run whose verdict is not judged" 'no numeric coverage verdict' $REPEAT --judge 0 "$T/rp-group.log"
rejects "a whole-property run that missed a region" 'coverage 14/15' $REPEAT --judge 0 "$T/rp-miss.log"
rejects "a run go test failed, whatever it printed" 'go test exited 1' $REPEAT --judge 1 "$T/rp-full.log"
accepts "a selected group that passed" $REPEAT --run '^TestAgentAgainstControlPlane$/^drain$' --judge 0 "$T/rp-group.log"
accepts "a selected test that passed" $REPEAT --run '^TestOther$' --judge 0 "$T/rp-other.log"
rejects "a selection that matched no test" 'no test passed' $REPEAT --run '^TestNoSuch$' --judge 0 "$T/rp-none.log"
# Astra's confirm review of n5-flake, finding 3: a group selector that matches no group.
# Go runs the parent, which passes having run nothing, and the driver printed PASS (1/1).
# The log is the one that run wrote (n5-flake-confirm-evidence/no-group/run-1.log).
cat > "$T/rp-nogroup.log" <<'EOF'
started 2026-12-25T23:11:29Z load 4.54 4.53 5.72
=== RUN   TestAgentAgainstControlPlane
MODEL COVERAGE TestAgentAgainstControlPlane: not judged (0 of 3 groups ran)
    agent_int_test.go:1661: what the cases reached:
--- PASS: TestAgentAgainstControlPlane (0.01s)
testing: warning: no tests to run
PASS
ok  	github.com/nickstrad/flamethrower/internal/agentprop	0.043s [no tests to run]
EOF
rejects "a group selector that matched no group (the parent's PASS, 0 of 3 groups ran)" 'no tests to run' $REPEAT --run '^TestAgentAgainstControlPlane$/^no-such-group$' --judge 0 "$T/rp-nogroup.log"
# The same without go test's warning: the parent's PASS line alone is not the group's.
grep -v 'no tests to run' "$T/rp-nogroup.log" > "$T/rp-nogroup-quiet.log"
rejects "a group selector with only the parent's PASS line" 'no subtest selected by' $REPEAT --run '^TestAgentAgainstControlPlane$/^no-such-group$' --judge 0 "$T/rp-nogroup-quiet.log"
rejects "a group selector when another group passed" 'no subtest selected by' $REPEAT --run '^TestAgentAgainstControlPlane$/^evict$' --judge 0 "$T/rp-group.log"
# A real single-group run (the result lines of n5-flake-confirm-evidence/drain/run-1.log).
cat > "$T/rp-drain.log" <<'EOF'
started 2026-12-25T23:11:10Z load 5.22 4.64 5.78
=== RUN   TestAgentAgainstControlPlane
=== RUN   TestAgentAgainstControlPlane/drain
MODEL COVERAGE TestAgentAgainstControlPlane: not judged (1 of 3 groups ran)
--- PASS: TestAgentAgainstControlPlane (17.12s)
    --- PASS: TestAgentAgainstControlPlane/drain (17.11s)
PASS
ok  	github.com/nickstrad/flamethrower/internal/agentprop	17.136s
EOF
accepts "a real single-group run that passed" $REPEAT --run '^TestAgentAgainstControlPlane$/^drain$' --judge 0 "$T/rp-drain.log"
accepts "a selector with an alternation, one of whose groups passed" $REPEAT --run '^TestAgentAgainstControlPlane$/^(drain|evict)$' --judge 0 "$T/rp-drain.log"

echo "== gate-selftest: check-agent-work.sh, in a throwaway repository"
R=$T/repo
mkdir -p "$R/agent_work/scripts" "$R/agent_work/worklog"
cp agent_work/scripts/check-agent-work.sh "$R/agent_work/scripts/"
printf -- '- `check-agent-work.sh` — copy under test\n' > "$R/agent_work/scripts/README.md"
git -C "$R" init -q
LOG=$R/agent_work/worklog/2026-01-01-selftest.md
worklog() { # PAIN SCRIPTS KNOWLEDGE QUESTIONS
  printf '# t\n\n## Pain points\n\n%s\n\n## Scripts\n\n%s\n\n## Knowledge\n\n%s\n\n## Questions\n\n%s\n' "$@" > "$LOG"
}
check() { ( cd "$R" && bash agent_work/scripts/check-agent-work.sh --all ); }
worklog 'none, nothing fought back' 'none, no script' 'none, nothing learned' none
accepts "a filled work log" check
worklog '' 'none, no script' 'none, nothing learned' none
rejects "an empty section" "section '## Pain points' is missing or empty" check
worklog 'none, fine' 'none' 'none, nothing learned' none
rejects "a bare none" 'says none without a reason' check
worklog 'none, fine' '<files added>' 'none, nothing learned' none
rejects "a template placeholder" 'still holds the template placeholder' check
rm "$LOG"
rejects "no work log at all" 'no new work-log file' check

echo "== gate-selftest: check-agent-work.sh, a model change must cite PLAN.md section 2.2-2.4"
mkdir -p "$R/internal/control"
echo 'package control_test' > "$R/internal/control/model_int_test.go"
echo 'package control_test' > "$R/internal/control/model_coverage_int_test.go"
git -C "$R" add -A >/dev/null && git -C "$R" -c user.name=t -c user.email=t@t commit -qm base
echo '// a model change' >> "$R/internal/control/model_int_test.go"
check_base() { ( cd "$R" && bash agent_work/scripts/check-agent-work.sh HEAD ); }
worklog 'none, fine' 'none, no script' 'none, nothing learned' none
rejects "a model change with no '## Model changes' section" "Model changes" check_base
printf '\n## Model changes\n\nFollows PLAN.md section 2.3 (Decide).\n' >> "$LOG"
accepts "a model change that cites PLAN.md section 2.3" check_base
git -C "$R" checkout -q -- internal/control/model_int_test.go
echo '// a required event dropped' >> "$R/internal/control/model_coverage_int_test.go"
worklog 'none, fine' 'none, no script' 'none, nothing learned' none
rejects "a coverage-list change with no '## Model changes' section" "Model changes" check_base

echo "== gate-selftest: check-agent-work.sh, a code change must say what it did to docs/diagram/"
R2=$T/repo-diagrams
mkdir -p "$R2/agent_work/scripts" "$R2/agent_work/worklog" "$R2/internal/x"
cp agent_work/scripts/check-agent-work.sh "$R2/agent_work/scripts/"
printf -- '- `check-agent-work.sh` — copy under test\n' > "$R2/agent_work/scripts/README.md"
echo 'package x' > "$R2/internal/x/x.go"
echo 'package x' > "$R2/internal/x/x_test.go"
git -C "$R2" init -q && git -C "$R2" add -A >/dev/null && git -C "$R2" -c user.name=t -c user.email=t@t commit -qm base
LOG2=$R2/agent_work/worklog/2026-01-01-selftest.md
log2() { printf '# t\n\n## Pain points\n\nnone, fine\n\n## Scripts\n\nnone, no script\n\n## Knowledge\n\nnone, nothing learned\n\n## Questions\n\nnone\n%s' "$1" > "$LOG2"; }
check2() { ( cd "$R2" && bash agent_work/scripts/check-agent-work.sh "$@" ); }
echo '// changed' >> "$R2/internal/x/x.go"
log2 ''
rejects "a product-code change with no '## Diagrams' section" "## Diagrams" check2 HEAD
log2 $'\n## Diagrams\n\nnone\n'
rejects "a '## Diagrams' section that says none without a reason" "says none without a reason" check2 HEAD
log2 $'\n## Diagrams\n\nnone: renames a local variable; no process, store or route moves\n'
accepts "a '## Diagrams' section with a reason" check2 HEAD
git -C "$R2" checkout -q -- internal/x/x.go
echo '// changed' >> "$R2/internal/x/x_test.go"
log2 ''
accepts "a test-only change with no '## Diagrams' section" check2 HEAD
accepts "--all over work logs written before the rule" check2 --all

echo "== gate-selftest: check-diagrams.py, in a throwaway repository"
R3=$T/repo-c4
mkdir -p "$R3/docs/diagram" "$R3/internal/httpapi"
printf 'package httpapi\n\nfunc (s *Server) Foo() { s.handle("GET /v1/x", nil) }\n' > "$R3/internal/httpapi/s.go"
printf '# d\n\n- [d.md](d.md)\n' > "$R3/docs/diagram/README.md"
diagram() { # TEXT-BLOCK-LINE ARROW-REF
  printf '# d\n\n## Diagram\n\n```mermaid\nflowchart LR\n  a["<b>A</b>"] -->|"(1)"| a\n```\n\n```text\n%s\n```\n\n## Boxes\n\n| Box | What | Code |\n|---|---|---|\n| **A** | a | `internal/httpapi/s.go` |\n\n## Arrows\n\n| Arrow | From | What | Code |\n|---|---|---|---|\n| (1) | A | x | %s |\n' "$1" "$2" > "$R3/docs/diagram/d.md"
}
cd3() { python3 "$REPO/agent_work/scripts/check-diagrams.py" "$R3"; }
diagram 'A ──(1)──▶ A' '`internal/httpapi/s.go:Server.Foo`, `GET /v1/x`'
accepts "a diagram whose drawings, tables and references agree" cd3
diagram 'A ─────▶ A' '`internal/httpapi/s.go:Server.Foo`'
rejects "an arrow missing from the text drawing" 'not in the text block' cd3
diagram 'B ──(1)──▶ B' '`internal/httpapi/s.go:Server.Foo`'
rejects "a box missing from the text drawing" "box 'A' is not in the text block" cd3
diagram 'A ──(1)──▶ A' '`internal/httpapi/s.go:Server.Bar`'
rejects "a symbol that does not exist" 'Server.Bar is not defined' cd3
diagram 'A ──(1)──▶ A' '`internal/httpapi/gone.go`'
rejects "a path that does not exist" 'does not exist' cd3
diagram 'A ──(1)──▶ A' '`POST /v1/x`'
rejects "a route that is not registered" 'is not registered' cd3
diagram "A ──(1)──▶ A$(printf '%*s' 100 x)" '`GET /v1/x`'
rejects "a text block wider than 100 columns" 'columns wide' cd3
mkdir -p "$R3/docs/diagram/diagrams"
printf 'print("A ──(1)──▶ A")\n' > "$R3/docs/diagram/diagrams/d.py"
diagram 'A ──(1)──▶ A' '`GET /v1/x`'
sed -i 's|^```text$|<!-- c4-text: diagrams/d.py -->\n```text|' "$R3/docs/diagram/d.md"
accepts "a text block that is what its drawing script prints" cd3
printf 'print("A ──(1)───▶ A")\n' > "$R3/docs/diagram/diagrams/d.py"
rejects "a text block its drawing script no longer prints" 'differs from what diagrams/d.py prints' cd3
python3 "$REPO/agent_work/scripts/check-diagrams.py" --update "$R3" >/dev/null
accepts "the same block after --update" cd3
printf '# d\n' > "$R3/docs/diagram/README.md"
rejects "an index that does not link a diagram" 'does not link d.md' cd3

cd "$REPO" || exit 2
[ $FAIL = 0 ] && echo "VERDICT: PASS" || echo "VERDICT: FAIL"
exit $FAIL
