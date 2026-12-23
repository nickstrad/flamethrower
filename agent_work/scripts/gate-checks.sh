# gate-checks.sh — the gate's verdicts on test logs, as functions, so gate-selftest.sh can
# feed them canned input. Source it (gate.sh does); it does nothing by itself. Each returns
# non-zero when the gate must fail.

# gate_skip_check LOG ALLOWLIST: every `--- SKIP:` name in LOG must match a glob in
# ALLOWLIST (CODING-APPROACH.md section 8.2). Prints the offending skips and a count.
gate_skip_check() {
  local log=$1 allowed pat name ok nskip=0 nbad=0
  allowed=$(sed -n 's/^\([^#[:space:]][^[:space:]]*\).*/\1/p' "$2")
  while read -r name; do
    nskip=$((nskip + 1)); ok=0
    for pat in $allowed; do
      # shellcheck disable=SC2053
      [[ $name == $pat ]] && { ok=1; break; }
    done
    [ $ok = 1 ] || { nbad=$((nbad + 1)); grep -A1 -- "--- SKIP: $name " "$log" | sed 's/^/    /'; }
  done < <(sed -n 's/^ *--- SKIP: \([^ ]*\) .*/\1/p' "$log")
  echo "gate: integration tests skipped: $nskip (not allowlisted: $nbad)"
  GATE_SKIPS_BAD=$nbad
  [ $nbad = 0 ]
}

# gate_ran_tests LOG: a -v test log that ran no test is not a pass.
gate_ran_tests() { [ "$(grep -c -- '^=== RUN' "$1")" -gt 0 ]; }

# gate_seed_check LOG: the pinned regression seed's test must have run and passed.
gate_seed_check() { grep -q -- '--- PASS: TestRebuildAndGCProperty_I10_I14 ' "$1"; }

# gate_restart_check LOG: the SeaweedFS restart contract must have run and passed.
gate_restart_check() { grep -q -- '--- PASS: TestS3WriteSurvivesRestart' "$1"; }

# gate_model_coverage LOG TEST: TEST printed "MODEL COVERAGE TEST: N/N" (it ran, passed its
# coverage verdict and reached every required event). Prints the line and any misses.
gate_model_coverage() {
  local line n
  line=$(grep -m1 -- "^MODEL COVERAGE $2: [0-9]*/[0-9]*$" "$1")
  echo "  ${line:-MODEL COVERAGE $2: did not run}"
  grep -- "^MODEL COVERAGE $2: never reached" "$1" | sed 's/^/  /'
  n=${line##*: }
  GATE_COVERAGE=$n
  [ -n "$line" ] && [ "${n%/*}" = "${n#*/}" ]
}
