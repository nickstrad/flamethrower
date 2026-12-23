#!/usr/bin/env bash
# sol-left-down.sh — run Sol's original s4-left-down fixture (SOL-1) against this tree.
#
# Usage: agent_work/scripts/sol-left-down.sh [RUNS]      (default 6)
# Env:   SOL_REF (default origin/sol/adversarial), SOL_KEEP=1 keeps each run's schema,
#        bucket prefix, cgroups and /tmp work directory.
#
# What it does: takes cluster.py and host_runs.py unmodified from SOL_REF into a scratch
# directory, builds bin/ from the current tree, and runs `cluster.py s4-left-down` RUNS
# times on this repository's compose Postgres and SeaweedFS (bucket flamethrower-demo).
# Each run boots real Firecracker VMs: an agent is SIGKILLed by its recorded PID with its
# VMM running and left down, the job finishes on a second agent, and the fixture fails if
# the dead node still holds an attempt directory or an attempt cgroup.
# Prints one line per run and `VERDICT: PASS` only if every run exits 0.
#
# Do NOT wrap this in `flock /run/lock/flamethrower-gate.lock`: cluster.py takes that lock
# itself, and an outer flock deadlocks it. Needs root, /dev/kvm, images/out/x86_64 (in a
# scratch worktree: symlink images/out from the main checkout) and the compose services up
# (never run `docker compose up` from a worktree).
set -u
cd "$(git rev-parse --show-toplevel)" || exit 2
RUNS=${1:-6}
REF=${SOL_REF:-origin/sol/adversarial}
[ "$(uname -m)" = x86_64 ] || { echo "VERDICT: FAIL (x86_64 hosts only, PLAN.md D26)"; exit 1; }
[ -d images/out/x86_64 ] || { echo "sol-left-down: images/out/x86_64 missing (make images, or symlink images/out)" >&2; exit 2; }
T=$(mktemp -d /tmp/flamethrower-sol-left-down.XXXXXX)
for f in cluster.py host_runs.py; do
  git show "$REF:agent_work/adversarial/sol/$f" > "$T/$f" || { echo "sol-left-down: cannot read $f from $REF" >&2; exit 2; }
done
# The fixture writes its JSON record under <tree>/agent_work/adversarial/sol/evidence.
EV=agent_work/adversarial/sol/evidence
made_ev=0; [ -d agent_work/adversarial ] || made_ev=1
mkdir -p "$EV"
GOFLAGS=-buildvcs=false make -s build || { echo "sol-left-down: build failed" >&2; exit 2; }
export GOMAXPROCS=2
export FLAME_PG_URL=${FLAME_PG_URL:-'postgres://flame:flame-dev@127.0.0.1:25432/flame?sslmode=disable'}
export FLAME_S3_ENDPOINT=${FLAME_S3_ENDPOINT:-http://127.0.0.1:28333}
export FLAME_S3_ACCESS_KEY=flamed FLAME_S3_SECRET_KEY=flamed-dev-secret FLAME_S3_BUCKET=flamethrower-demo
echo "tree $(git rev-parse --short HEAD) ($(git status --short | grep -vc '^??') modified files), driver $(sha256sum "$T/cluster.py" | cut -c1-12) from $REF, logs in $T"
bad=0
for i in $(seq 1 "$RUNS"); do
  timeout 400 python3 "$T/cluster.py" s4-left-down > "$T/run-$i.log" 2>&1; rc=$?
  [ $rc -eq 0 ] || bad=$((bad + 1))
  dirs=$(grep -o '"while_left_down": \[[^]]*\]' "$T/run-$i.log" | grep -c 'attempts/')
  cgs=$(grep -o '"left_cgroups": \[[^]]*\]' "$T/run-$i.log" | grep -c 'attempt-')
  echo "run $i: exit $rc; left while down: attempt directory $([ "$dirs" -gt 0 ] && echo YES || echo no), attempt cgroup $([ "$cgs" -gt 0 ] && echo YES || echo no)"
  if [ "${SOL_KEEP:-}" != 1 ]; then
    # Clean only what this run named: its own schema/prefix ID and work directory.
    id=$(grep -o 'schema/prefix sol_[0-9a-f]\{12\}' "$T/run-$i.log" | awk '{print $2}' | head -1)
    w=$(grep -o '^fixture /tmp/flamethrower-sol-leftdown-[A-Za-z0-9_]\{8\}' "$T/run-$i.log" | awk '{print $2}' | head -1)
    if [ -n "$id" ]; then
      for a in dead survivor; do
        d=/sys/fs/cgroup/flamethrower/agent-$id-$a
        [ -d "$d" ] && find "$d" -depth -type d -exec rmdir {} \; 2>/dev/null
      done
      psql "$FLAME_PG_URL" -qAt -c "drop schema if exists \"$id\" cascade" >/dev/null 2>&1
      scripts/clean-demo-store.sh --prefix "$id" >/dev/null 2>&1
    fi
    [ -n "$w" ] && rm -rf -- "$w"
  fi
done
rm -f "$EV"/left-down*.json; rmdir "$EV" 2>/dev/null
[ $made_ev = 1 ] && rmdir agent_work/adversarial/sol agent_work/adversarial 2>/dev/null
if [ $bad -eq 0 ]; then echo "VERDICT: PASS ($RUNS/$RUNS runs)"; exit 0; fi
echo "VERDICT: FAIL ($bad of $RUNS runs broke the left-down oracle; logs in $T)"
exit 1
