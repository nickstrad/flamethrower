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
# failed), this launcher runs scripts/demo-cluster-recover.sh into the same log before it
# writes the exit file, for the run it launched and for no other: it gives the demo its
# run ID (DEMO_RUN_ID), refuses to start when a state directory of that ID is already
# there, and afterwards looks only at that one directory. Any other run's leftover state
# is not this launcher's to read: the demo refuses to start beside it, and
# `scripts/demo-cluster-recover.sh` lists it for a person to decide. If the launcher is
# killed too, run scripts/demo-cluster-recover.sh by hand: it needs nothing from either.
set -euo pipefail
[ $# -ge 2 ] || { sed -n '2,10p' "$0"; exit 2; }
run=$1 tag=$2; shift 2
repo=$(git rev-parse --show-toplevel)
mkdir -p "$run/demo-cluster-$tag"
run=$(cd "$run" && pwd)   # absolute: the demo records paths under it in its state file
cd "$repo"
( set +e
  log=$run/demo-cluster-$tag.log
  # The same default as scripts/lib-cluster.sh (CLUSTER_STATE_ROOT).
  id=$(date -u +%H%M%S)_$BASHPID
  sdir=${DEMO_STATE_ROOT:-/var/lib/flamethrower-demo/cluster}/$id
  if [ -e "$sdir" ] || [ -L "$sdir" ]; then
    echo "== run-demo-cluster: $sdir is already there before this run started; not launching, and not touching it" > "$log"
    echo 2 > "$run/demo-cluster-$tag.exit"; exit 0
  fi
  flock /run/lock/flamethrower-gate.lock env DEMO_RUN_ID="$id" DEMO_EVIDENCE_DIR="$run/demo-cluster-$tag" make demo-cluster "$@" > "$log" 2>&1
  rc=$?
  if [ -e "$sdir" ] || [ -L "$sdir" ]; then
    echo "== run-demo-cluster: the run this launcher started ($id) has a teardown to finish: $sdir" >> "$log"
    flock /run/lock/flamethrower-gate.lock scripts/demo-cluster-recover.sh "$sdir" >> "$log" 2>&1
    echo "== run-demo-cluster: scripts/demo-cluster-recover.sh exited $?" >> "$log"
  fi
  echo $rc > "$run/demo-cluster-$tag.exit" ) < /dev/null > /dev/null 2>&1 &
echo $! > "$run/demo-cluster-$tag.pid"
disown
echo "demo-cluster $tag: pid $(cat "$run/demo-cluster-$tag.pid"), log $run/demo-cluster-$tag.log"
