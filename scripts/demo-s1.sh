#!/usr/bin/env bash
# demo-s1.sh — slice 1 harness: one job, one microVM, one machine (PLAN.md slice 1).
#
# Runs `flame run-local` once per row of the classification table that needs no control
# plane, plus a guest that leaves children running and a launcher killed mid-run.
# Oracle: fixed fixtures — expected classification, exit code and the sha256 of the
# expected output payload (computed from the expected tree with `flame debug pack-sha`).
# No database or bucket is consulted. Prints VERDICT: PASS / FAIL.
set -u
cd "$(dirname "$0")/.."
FLAME=bin/flame
W=$(mktemp -d /tmp/flamethrower-demo-s1.XXXXXX)
trap 'rm -rf "$W"' EXIT
FAIL=0
printf 'flamethrower demo-s1 fixture\n' > "$W/data.bin"
head -c 1048576 /dev/urandom >> "$W/data.bin"

expect_payload() { # tree-builder-fn -> sha
  rm -rf "$W/expect"; mkdir -p "$W/expect"; "$@"; $FLAME debug pack-sha "$W/expect" | cut -d' ' -f1
}
tree_sum() { echo "$(sha256sum < "$W/data.bin" | cut -d' ' -f1)  /work/in/data.bin" > "$W/expect/sum.txt"; }
tree_empty() { :; }
tree_partial() { echo partial > "$W/expect/x.txt"; }
tree_children() { echo done > "$W/expect/d.txt"; }

# judge JSON WANT_STATE/REASON WANT_EXIT WANT_PAYLOAD_SHA WANT_TRUNC(true|false): sets
# GOT, GOT_EXIT, GOT_SHA, GOT_TRUNC; succeeds only if all four match the fixture.
judge() {
  local out=$1
  GOT=$(echo "$out" | sed -n 's/.*"state": "\(.*\)".*/\1/p')/$(echo "$out" | sed -n 's/.*"reason": "\(.*\)".*/\1/p')
  GOT_EXIT=$(echo "$out" | sed -n 's/.*"exit_code": \(.*\),/\1/p')
  GOT_SHA=$(echo "$out" | sed -n 's/.*"output_sha256": "\(.*\)".*/\1/p')
  GOT_TRUNC=$(echo "$out" | sed -n 's/.*"log_truncated": \(.*\),/\1/p')
  [ "$GOT" = "$2" ] && [ "$GOT_EXIT" = "$3" ] && [ "$GOT_SHA" = "$4" ] && [ "${GOT_TRUNC:-false}" = "$5" ]
}
# name | expected state/reason | expected exit | expected payload sha ("" = none) | run-local args
run_case() {
  local name=$1 want=$2 wantexit=$3 wantsha=$4; shift 4
  local out; out=$($FLAME run-local --json --input data.bin="$W/data.bin" "$@" 2>"$W/$name.err")
  local ok=PASS
  judge "$out" "$want" "$wantexit" "$wantsha" "${WANT_TRUNC:-false}" || ok=FAIL
  printf '  %-4s %-18s %-26s exit=%-5s payload=%s log_truncated=%s\n' "$ok" "$name" "$GOT" "$GOT_EXIT" "${GOT_SHA:0:19}" "${GOT_TRUNC:-false}"
  [ $ok = PASS ] || { FAIL=1; echo "        want $want exit=$wantexit payload=$wantsha log_truncated=${WANT_TRUNC:-false}"; tail -3 "$W/$name.err"; }
}

echo "== demo-s1: one job, one microVM, one machine ($(uname -m))"
SUM=$(expect_payload tree_sum); EMPTY=$(expect_payload tree_empty)
PARTIAL=$(expect_payload tree_partial); CHILD=$(expect_payload tree_children)
# The judge must reject output that differs from the fixture in any one field.
CANNED='{
  "state": "SUCCEEDED",
  "reason": "ok",
  "exit_code": 0,
  "output_sha256": "sha256:aaaa",
  "log_truncated": false,
}'
judge "$CANNED" SUCCEEDED/ok 0 sha256:aaaa false || { echo "  FAIL the case judge rejects a matching output"; FAIL=1; }
for bad in "FAILED/ok 0 sha256:aaaa false" "SUCCEEDED/ok 3 sha256:aaaa false" "SUCCEEDED/ok 0 sha256:bbbb false" "SUCCEEDED/ok 0 sha256:aaaa true"; do
  # shellcheck disable=SC2086
  if judge "$CANNED" $bad; then echo "  FAIL negative leg: the case judge accepted ($bad)"; FAIL=1; else echo "  PASS negative leg: the case judge rejects ($bad)"; fi
done

run_case success          SUCCEEDED/ok              0    "$SUM"     --out "$W/out-success" -- /bin/sh -c 'sha256sum /work/in/data.bin > /work/out/sum.txt'
run_case empty_output     SUCCEEDED/ok              0    "$EMPTY"   -- /bin/true
run_case exit_nonzero     FAILED/exit_nonzero       3    "$PARTIAL" -- /bin/sh -c 'echo partial > /work/out/x.txt; exit 3'
run_case run_timeout      TIMED_OUT/run_timeout     null ""         --timeout 3s --out "$W/out-timeout" -- /bin/sh -c 'echo x > /work/out/x; sleep 600'
run_case output_too_large FAILED/output_too_large   0    ""         --output-mib 1 -- /bin/sh -c 'head -c 3000000 /dev/zero > /work/out/big'
run_case guest_crash      FAILED/guest_crashed      null ""         -- /bin/sh -c 'echo c > /proc/sysrq-trigger; sleep 30'
run_case guest_oom        FAILED/guest_crashed      null ""         --mem-mib 128 --scratch-mib 16 -- /bin/sh -c 'a=xxxxxxxx; while true; do a="$a$a"; done'
# Row 5 (PLAN.md D32): a link in /work/out is committed as an invalid record, not left
# uncommitted (which read guest_crashed before), and nothing is published.
run_case output_link      FAILED/output_invalid     0    ""         --out "$W/out-link" -- /bin/sh -c 'echo kept > /work/out/a.txt; ln -s /etc/passwd /work/out/link'
# The same guest without --json echoes its console: flame-init names the refused file.
$FLAME run-local -- /bin/sh -c 'ln -s /etc/passwd /work/out/link' > "$W/link-console.out" 2>&1
if grep -q 'flame-init: /work/out not published.*"link"' "$W/link-console.out" && grep -q 'FAILED output_invalid' "$W/link-console.out"; then
  echo "  PASS output_link: the guest named the refused file on the console: $(grep -o 'flame-init: /work/out not published.*' "$W/link-console.out" | head -1 | cut -c1-90)"
else echo "  FAIL output_link: no flame-init refusal line naming the link"; tail -3 "$W/link-console.out"; FAIL=1; fi
n=$(find "$W/out-link" -mindepth 1 2>/dev/null | wc -l)
[ "$n" = 0 ] && echo "  PASS negative leg: --out is left empty for the invalid output (it held a.txt and a link)" \
  || { echo "  FAIL negative leg: $n entries published for an invalid output"; FAIL=1; }
WANT_TRUNC=true run_case chatty_log_cap SUCCEEDED/ok   0    "$EMPTY"   --log-mib 1 --timeout 120s -- /bin/sh -c 'yes chatty-guest-line-0123456789 | head -c 1200000'
run_case children_left    SUCCEEDED/ok              0    "$CHILD"   -- /bin/sh -c 'sleep 1000 & sleep 1000 & echo done > /work/out/d.txt'

# "leaves the verified output in a directory", and a run that did not commit leaves none.
if cmp -s "$W/out-success/sum.txt" <(echo "$(sha256sum < "$W/data.bin" | cut -d' ' -f1)  /work/in/data.bin"); then
  echo "  PASS --out holds the verified output of the success case"
else echo "  FAIL --out does not hold the expected output: $(ls "$W/out-success" 2>&1)"; FAIL=1; fi
n=$(find "$W/out-timeout" -type f 2>/dev/null | wc -l)
[ "$n" = 0 ] && echo "  PASS negative leg: --out is left empty by the run killed at its timeout (it had written a file)" \
  || { echo "  FAIL negative leg: $n files published for a timed-out run"; FAIL=1; }

# Kill the launching process mid-run: no VMM may survive (parent-death signal; cgroup).
$FLAME run-local --json -- /bin/sleep 600 > /dev/null 2>"$W/kill.err" &
LPID=$!
CG=/sys/fs/cgroup/flamethrower/run-local-$LPID
VMM=""
for _ in $(seq 1 100); do
  VMM=$(cat "$CG"/attempt-*/cgroup.procs 2>/dev/null | head -1)
  [ -n "$VMM" ] && break; sleep 0.1
done
if [ -z "$VMM" ]; then
  echo "  FAIL kill_launcher     no VMM appeared"; FAIL=1
else
  kill -9 "$LPID"; wait "$LPID" 2>/dev/null
  sleep 1
  if kill -0 "$VMM" 2>/dev/null; then
    echo "  FAIL kill_launcher     VMM $VMM survived its launcher $LPID"; FAIL=1
  else
    left=$(cat "$CG"/attempt-*/cgroup.procs 2>/dev/null | wc -l)
    [ "$left" = 0 ] && echo "  PASS kill_launcher     launcher $LPID SIGKILLed mid-run; VMM $VMM gone; attempt cgroup empty" \
                    || { echo "  FAIL kill_launcher     $left processes left in $CG"; FAIL=1; }
  fi
  # What a restarted agent does: remove the empty leftover cgroups.
  for d in "$CG"/attempt-*; do [ -d "$d" ] && rmdir "$d"; done; rmdir "$CG" 2>/dev/null
fi

[ $FAIL = 0 ] && echo "VERDICT: PASS" || { echo "VERDICT: FAIL"; exit 1; }
