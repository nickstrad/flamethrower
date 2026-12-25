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

# GATE_SEED_TESTS: the tests `make test-seeds` replays a pinned seed on, one per seed.
GATE_SEED_TESTS="TestRebuildAndGCProperty_I10_I14 TestAgentAgainstControlPlane/drain"

# gate_seed_check LOG: every pinned regression seed's test must have run and passed.
# Prints the ones that did not.
gate_seed_check() {
  local t rc=0
  for t in $GATE_SEED_TESTS; do
    grep -q -- "^ *--- PASS: $t " "$1" || { echo "  pinned seed: no PASS line for $t"; rc=1; }
  done
  return $rc
}

# gate_show_failures LOG [MAX]: print what each failing test of a `go test -v` log said,
# so a failed gate shows the assertion and not only the test's name. Output lines belong
# to the top-level test named by the last `=== RUN`, `=== CONT` or `=== NAME` line (so
# parallel tests are kept apart); a test's lines are printed when its `--- FAIL` line
# comes, with its subtests' result lines, at most MAX lines of them (default 200: the
# first 40 and the last 160, where rapid puts the failure and a property its tally).
# A panic (a test timeout is one) is printed from its `panic:` line to the package's
# result line. A package that failed with no failing test shown (a build error, a
# TestMain that exited) gets the lines since the previous package's result line.
gate_show_failures() {
  awk -v max="${2:-200}" '
    function show(t,   i, n, head) {
      n = cnt[t]; head = 40
      print "---- failing test " t ": its output (" n " lines) ----"
      for (i = 1; i <= n; i++) {
        if (n > max && i == head + 1) print "    ... " (n - max) " lines left out; the kept log has them ..."
        if (n <= max || i <= head || i > n - (max - head)) print buf[t, i]
      }
      shown++
    }
    function forget(t,   i) { for (i = 1; i <= cnt[t]; i++) delete buf[t, i]; cnt[t] = 0 }
    function top(s) { sub(/\/.*/, "", s); return s }
    # The result line of a package ends it.
    /^(ok  |FAIL|\?   )\t/ {
      if (pending != "") { show(pending); pending = "" }
      if ($1 == "FAIL" && shown == 0 && nloose > 0) {
        print "---- " $0 ": no failing test printed; the package said ----"
        for (i = (nloose > max ? nloose - max + 1 : 1); i <= nloose; i++) print loose[i]
      }
      shown = 0; nloose = 0; panicking = 0; cur = ""
      next
    }
    panicking { print; next }
    /^panic: / {
      if (pending != "") { show(pending); pending = "" }
      print "---- panic" (cur != "" ? " while " cur " ran" : "") " ----"
      if (cur != "" && cnt[cur] > 0 && !(cur in done)) show(cur)
      print; panicking = 1; shown++; next
    }
    /^=== (RUN|CONT|NAME) / { cur = top($3) }
    /^--- (PASS|FAIL|SKIP): / {
      # A top-level result; the result lines of its subtests follow, indented.
      if (pending != "") { show(pending); pending = "" }
      t = $3; buf[t, ++cnt[t]] = $0; done[t] = 1
      if ($2 == "FAIL:") pending = t; else forget(t)
      tail = t; next
    }
    tail != "" && /^ +--- (PASS|FAIL|SKIP): / { if (cnt[tail] > 0) buf[tail, ++cnt[tail]] = $0; next }
    { tail = "" }
    cur != "" { buf[cur, ++cnt[cur]] = $0; next }
    { loose[++nloose] = $0 }
    END { if (pending != "") show(pending) }
  ' "$1"
}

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
