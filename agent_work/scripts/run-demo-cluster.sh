#!/usr/bin/env bash
# run-demo-cluster.sh RUN_DIR TAG [make variables...] — `make demo-cluster` detached, under
# the host-wide gate lock (it boots microVMs on vm-1, so it queues behind a running gate or
# demo set), with a log, a recorded PID and an exit file:
#   RUN_DIR/demo-cluster-TAG.log, .pid, .exit, and RUN_DIR/demo-cluster-TAG/ holding the
#   control host's before and after snapshots (ctl-before.txt, ctl-after.txt).
# Run from the checkout that is to be tested. Example:
#   agent_work/scripts/run-demo-cluster.sh /root/runs/my-run run1
#   agent_work/scripts/run-demo-cluster.sh /root/runs/my-run run1 CLUSTER_CTL_SSH=me@host CLUSTER_CTL_ADDR=100.x.y.z
# Do not edit scripts/demo-cluster.sh, scripts/lib-*.sh or deploy/install/ while it runs.
# The control host's before and after snapshots and the list of commands that changed it
# (lab-mutations.log) are kept in RUN_DIR/demo-cluster-TAG/.
# If the demo ends without finishing its teardown (its shell was killed, an uninstall
# failed), this launcher runs scripts/demo-cluster-recover.sh for every run whose shell is
# dead, into the same log, before it writes the exit file. If the launcher is killed too,
# run scripts/demo-cluster-recover.sh by hand: it needs nothing from either.
set -euo pipefail
[ $# -ge 2 ] || { sed -n '2,10p' "$0"; exit 2; }
run=$1 tag=$2; shift 2
repo=$(git rev-parse --show-toplevel)
mkdir -p "$run/demo-cluster-$tag"
cd "$repo"
( set +e
  flock /run/lock/flamethrower-gate.lock env DEMO_EVIDENCE_DIR="$run/demo-cluster-$tag" make demo-cluster "$@" > "$run/demo-cluster-$tag.log" 2>&1
  rc=$?
  for f in "${DEMO_STATE_ROOT:-/var/tmp/flamethrower-demo-cluster}"/*/state; do
    [ -f "$f" ] || continue
    echo "== run-demo-cluster: $(dirname "$f") has a teardown to finish" >> "$run/demo-cluster-$tag.log"
    flock /run/lock/flamethrower-gate.lock scripts/demo-cluster-recover.sh "$(dirname "$f")" >> "$run/demo-cluster-$tag.log" 2>&1
  done
  echo $rc > "$run/demo-cluster-$tag.exit" ) < /dev/null > /dev/null 2>&1 &
echo $! > "$run/demo-cluster-$tag.pid"
disown
echo "demo-cluster $tag: pid $(cat "$run/demo-cluster-$tag.pid"), log $run/demo-cluster-$tag.log"
