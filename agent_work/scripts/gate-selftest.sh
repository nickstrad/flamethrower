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

echo "== gate-selftest: pinned seed"
printf -- '--- PASS: TestRebuildAndGCProperty_I10_I14 (3.10s)\n' > "$T/seed.log"
accepts "the seed test's PASS line" gate_seed_check "$T/seed.log"
rejects "a log with no PASS line for it" '' gate_seed_check "$T/none.log"
printf -- '--- SKIP: TestRebuildAndGCProperty_I10_I14 (0.00s)\n--- PASS: TestRebuildAndGCProperty_I10_I14_Seed1 (1.00s)\nok  pkg 1s\n' > "$T/seed-other.log"
rejects "a skip of it beside another test's PASS" '' gate_seed_check "$T/seed-other.log"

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
