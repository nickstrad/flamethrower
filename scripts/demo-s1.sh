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

# name | expected state/reason | expected exit | expected payload sha ("" = none) | run-local args
run_case() {
  local name=$1 want=$2 wantexit=$3 wantsha=$4; shift 4
  local out; out=$($FLAME run-local --json --input data.bin="$W/data.bin" "$@" 2>"$W/$name.err")
  local got exit sha trunc
  got=$(echo "$out" | sed -n 's/.*"state": "\(.*\)".*/\1/p')/$(echo "$out" | sed -n 's/.*"reason": "\(.*\)".*/\1/p')
  exit=$(echo "$out" | sed -n 's/.*"exit_code": \(.*\),/\1/p')
  sha=$(echo "$out" | sed -n 's/.*"output_sha256": "\(.*\)".*/\1/p')
  trunc=$(echo "$out" | sed -n 's/.*"log_truncated": \(.*\),/\1/p')
  local ok=PASS
  [ "$got" = "$want" ] || ok=FAIL
  [ "$exit" = "$wantexit" ] || ok=FAIL
  [ "$sha" = "$wantsha" ] || ok=FAIL
  [ -n "${WANT_TRUNC:-}" ] && { [ "$trunc" = true ] || ok=FAIL; }
  printf '  %-4s %-18s %-26s exit=%-5s payload=%s%s\n' "$ok" "$name" "$got" "$exit" "${sha:0:19}" "${WANT_TRUNC:+ log_truncated=$trunc}"
  [ $ok = PASS ] || { FAIL=1; echo "        want $want exit=$wantexit payload=$wantsha"; tail -3 "$W/$name.err"; }
}

echo "== demo-s1: one job, one microVM, one machine ($(uname -m))"
SUM=$(expect_payload tree_sum); EMPTY=$(expect_payload tree_empty)
PARTIAL=$(expect_payload tree_partial); CHILD=$(expect_payload tree_children)
run_case success          SUCCEEDED/ok              0    "$SUM"     -- /bin/sh -c 'sha256sum /work/in/data.bin > /work/out/sum.txt'
run_case empty_output     SUCCEEDED/ok              0    "$EMPTY"   -- /bin/true
run_case exit_nonzero     FAILED/exit_nonzero       3    "$PARTIAL" -- /bin/sh -c 'echo partial > /work/out/x.txt; exit 3'
run_case run_timeout      TIMED_OUT/run_timeout     null ""         --timeout 3s -- /bin/sleep 600
run_case output_too_large FAILED/output_too_large   0    ""         --output-mib 1 -- /bin/sh -c 'head -c 3000000 /dev/zero > /work/out/big'
run_case guest_crash      FAILED/guest_crashed      null ""         -- /bin/sh -c 'echo c > /proc/sysrq-trigger; sleep 30'
run_case guest_oom        FAILED/guest_crashed      null ""         --mem-mib 128 --scratch-mib 16 -- /bin/sh -c 'a=xxxxxxxx; while true; do a="$a$a"; done'
WANT_TRUNC=1 run_case chatty_log_cap SUCCEEDED/ok   0    "$EMPTY"   --log-mib 1 --timeout 120s -- /bin/sh -c 'yes chatty-guest-line-0123456789 | head -c 1200000'
run_case children_left    SUCCEEDED/ok              0    "$CHILD"   -- /bin/sh -c 'sleep 1000 & sleep 1000 & echo done > /work/out/d.txt'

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
