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
# to the test named by the last `=== RUN`, `=== CONT` or `=== NAME` line (so parallel
# tests are kept apart) and are kept under its top-level test; a top-level test's lines
# are printed when its `--- FAIL` line comes, with its subtests' result lines. The test's
# own result line and its failing subtests' are always printed. Of everything else at
# most MAX lines are printed (default 200), and what the failing subtests and the test
# itself said has the first call on them: nothing a passing subtest printed, neither its
# chatter nor its result line, uses a line the failure needs (one failing subtest among
# 200 empty passing ones lost its only assertion to their 200 result lines: Astra's
# confirm review of n5-flake, finding 2). What the failure leaves goes to the passing
# subtests' result lines, and what those leave to their chatter. Each kind keeps its first
# 40 lines and the rest of its share from its end, where rapid puts the failure and a
# property its tally.
# A panic (a test timeout is one) is printed from its `panic:` line to the package's
# result line. A package that failed with no failing test shown (a build error, a
# TestMain that exited) gets the lines since the previous package's result line.
gate_show_failures() {
  awk -v max="${2:-200}" '
    # window(m, k, share): of m lines, is the k-th inside a share that keeps the first 40
    # and the last share-40 (the first share when the share is 40 or less)?
    function window(m, k, share,   head) {
      if (m <= share) return 1
      head = (share < 40 ? share : 40)
      return k <= head || k > m - (share - head)
    }
    function show(t,   i, n, nfail, npass, nq, sfail, spass, sq, kf, kp, kq, keep, out, gap) {
      n = cnt[t]; nfail = 0; npass = 0; nq = 0
      # kind: r the result line of the test or of a subtest that failed, q the result line
      # of a subtest that passed (or was skipped), f said by the test itself or a subtest
      # that failed, p said by a subtest that passed.
      for (i = 1; i <= n; i++) {
        if (own[t, i] == "") { if (res[t, i] == "FAIL:") kind[i] = "r"; else { kind[i] = "q"; nq++ } }
        else if (own[t, i] == t || (own[t, i] in failed)) { kind[i] = "f"; nfail++ }
        else { kind[i] = "p"; npass++ }
      }
      # The failure first, then the passing result lines, then the passing chatter.
      sfail = (nfail < max ? nfail : max)
      sq = (nq < max - sfail ? nq : max - sfail)
      spass = max - sfail - sq
      print "---- failing test " t ": its output (" n " lines) ----"
      kf = 0; kp = 0; kq = 0; out = 0
      for (i = 1; i <= n; i++) {
        if (kind[i] == "r") keep = 1
        else if (kind[i] == "f") keep = window(nfail, ++kf, sfail)
        else if (kind[i] == "q") keep = window(nq, ++kq, sq)
        else keep = window(npass, ++kp, spass)
        if (keep) {
          if (out > 0) print "    ... " out " lines left out" (gap ? " (" gap " of them from subtests that passed)" : "") "; the kept log has them ..."
          out = 0; gap = 0
          print buf[t, i]
        } else { out++; if (kind[i] == "p" || kind[i] == "q") gap++ }
      }
      shown++
    }
    function forget(t,   i) { for (i = 1; i <= cnt[t]; i++) { delete buf[t, i]; delete own[t, i]; delete res[t, i] } cnt[t] = 0 }
    function top(s) { sub(/\/.*/, "", s); return s }
    # The result line of a package ends it.
    /^(ok  |FAIL|\?   )\t/ {
      if (pending != "") { show(pending); pending = "" }
      if ($1 == "FAIL" && shown == 0 && nloose > 0) {
        print "---- " $0 ": no failing test printed; the package said ----"
        for (i = (nloose > max ? nloose - max + 1 : 1); i <= nloose; i++) print loose[i]
      }
      shown = 0; nloose = 0; panicking = 0; cur = ""; full = ""
      next
    }
    panicking { print; next }
    /^panic: / {
      if (pending != "") { show(pending); pending = "" }
      print "---- panic" (cur != "" ? " while " cur " ran" : "") " ----"
      if (cur != "" && cnt[cur] > 0 && !(cur in done)) show(cur)
      print; panicking = 1; shown++; next
    }
    /^=== (RUN|CONT|NAME) / { full = $3; cur = top($3) }
    /^--- (PASS|FAIL|SKIP): / {
      # A top-level result; the result lines of its subtests follow, indented.
      if (pending != "") { show(pending); pending = "" }
      t = $3; buf[t, ++cnt[t]] = $0; own[t, cnt[t]] = ""; res[t, cnt[t]] = "FAIL:"; done[t] = 1
      if ($2 == "FAIL:") pending = t; else forget(t)
      tail = t; next
    }
    tail != "" && /^ +--- (PASS|FAIL|SKIP): / {
      if (cnt[tail] > 0) { buf[tail, ++cnt[tail]] = $0; own[tail, cnt[tail]] = ""; res[tail, cnt[tail]] = $2; if ($2 == "FAIL:") failed[$3] = 1 }
      next
    }
    { tail = "" }
    cur != "" { buf[cur, ++cnt[cur]] = $0; own[cur, cnt[cur]] = full; next }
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
