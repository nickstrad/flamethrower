#!/usr/bin/env bash
# run-demos.sh — run the slice demos one after another and summarise their verdicts.
#
# Usage: agent_work/scripts/run-demos.sh OUTDIR [TARGET...]
#        (default targets: demo-s0 demo-s1 demo-s1-arm64 demo-s2 ... demo-s8)
# Each `make <target>` writes OUTDIR/<target>.log; OUTDIR/summary.txt gets one line per
# target: "<target> rc=<exit> <last VERDICT line>". Runs serially (demos boot VMs; vm-1
# takes at most four, AGENTS.md section 4), starting from an emptied demo bucket
# (scripts/clean-demo-store.sh) and cleaning again between demos only if the bucket
# reports more than 80 of 100 volumes. Exit 0 when every target's last verdict is PASS
# or PENDING; 1 otherwise. Meant to be run detached, with its own exit file.
set -u
cd "$(git rev-parse --show-toplevel)" || exit 2
[ $# -ge 1 ] || { echo "usage: $0 OUTDIR [TARGET...]" >&2; exit 2; }
OUT=$1; shift
mkdir -p "$OUT" || exit 2
TARGETS=("$@")
[ ${#TARGETS[@]} -gt 0 ] || TARGETS=(demo-s0 demo-s1 demo-s1-arm64 demo-s2 demo-s3 demo-s4 demo-s5 demo-s6 demo-s7 demo-s8)
: > "$OUT/summary.txt"
scripts/clean-demo-store.sh > "$OUT/clean-0.log" 2>&1 || echo "clean-demo-store failed (see clean-0.log)" >> "$OUT/summary.txt"
rc=0
for t in "${TARGETS[@]}"; do
  used=$(scripts/clean-demo-store.sh --status 2>/dev/null | sed -n 's/.*volume:\([0-9]*\)\/100.*/\1/p' | head -1)
  if [ -n "$used" ] && [ "$used" -gt 80 ]; then scripts/clean-demo-store.sh > "$OUT/clean-$t.log" 2>&1; fi
  make -s "$t" > "$OUT/$t.log" 2>&1; trc=$?
  v=$(grep -E 'VERDICT: ' "$OUT/$t.log" | tail -1 | sed 's/^ *//')
  echo "$t rc=$trc ${v:-no verdict}" | tee -a "$OUT/summary.txt"
  case "$v" in *"VERDICT: PASS"*|*"VERDICT: PENDING"*) ;; *) rc=1 ;; esac
done
exit $rc
