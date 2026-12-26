#!/usr/bin/env bash
# shellcheck disable=SC2317,SC2015,SC2016,SC2029,SC2034,SC2154  # the house `check && ok || no` idiom; ctl commands expand on the control host; variables set here are read by the libraries
# demo-cluster-recover.sh — finish the teardown of a `make demo-cluster` run that did not
# finish it: its shell was killed (the EXIT trap of a SIGKILLed shell never runs), an
# uninstall failed, or the control host could not be reached. Run as root on the host the
# demo ran on:
#
#   scripts/demo-cluster-recover.sh               list the runs with a teardown to finish
#   scripts/demo-cluster-recover.sh STATE_DIR     finish that run's teardown
#
# It needs nothing from the demo's shell. A run records what it is about to do in
# STATE_DIR/state (STATE_DIR is /var/lib/flamethrower-demo/cluster/<run>) before doing it,
# and keeps the release, which holds both uninstallers, beside that file. This command
# runs the same teardown the demo runs (cluster_teardown in scripts/lib-cluster.sh): the
# nftables table on this host first (it holds the link cut's drop rule), the node installs
# by their manifests, the run's slice, drop-ins, cgroup and lock files, then the control
# plane on the control host and the directory the run made there. Each uninstaller's exit
# status is checked and each host inspected before anything a retry needs is deleted; when
# something is still there it says what, keeps the state and exits 1, and can be run again.
# It refuses while the shell that wrote the state file is still running.
#
# What it reads, it reads as root, so it reads only what root alone could have written
# (scripts/lib-cluster.sh, state_open): STATE_DIR must be a directory directly under the
# state root; every component of the path is looked at with lstat and must not be a
# symbolic link, belong to another user, or be writable by group or others; the state
# file is parsed as KEY=VALUE lines against a fixed list of keys and is never executed.
# Listing and recovering apply the same checks. A path or file that fails them is named
# with the reason and left exactly as it is: not read, not listed as a run, not removed.
# Exit: 0 everything of the run is verified gone (or, listing, nothing was refused);
# 1 something is left (or, listing, an entry was refused); 2 usage, a run that is still
# alive, or a state path or file that is refused.
set -u
# shellcheck source=scripts/lib-demo.sh
. "$(dirname "$0")/lib-demo.sh"
cd "$REPO" || exit 2
[ "$(id -u)" = 0 ] || { echo "demo-cluster-recover: run as root"; exit 2; }
# shellcheck source=scripts/lib-cluster.sh
. "$(dirname "$0")/lib-cluster.sh"
if [ $# = 0 ]; then
  state_root_status; rc=$?
  [ $rc != 3 ] || { echo "demo-cluster-recover: no run under $CLUSTER_STATE_ROOT has a teardown to finish"; exit 0; }
  [ $rc = 0 ] || { echo "demo-cluster-recover: the state root $CLUSTER_STATE_ROOT is refused, nothing under it was read: $STATE_WHY"; exit 2; }
  n=0 refused=0
  while IFS= read -r d; do
    [ -n "$d" ] || continue
    n=$((n + 1))
    if ! state_open "$d/state"; then refused=1; echo "$d: REFUSED, not read as a run and not touched: $STATE_WHY"
    elif state_owner_alive; then echo "$d: its demo is still running"
    else echo "$d: to finish its teardown: scripts/demo-cluster-recover.sh $d"; fi
  done <<<"$(state_root_entries)"
  [ $n != 0 ] || echo "demo-cluster-recover: no run under $CLUSTER_STATE_ROOT has a teardown to finish"
  exit $refused
fi
SDIR=${1%/}; SDIR=${SDIR%/state}; SFILE=$SDIR/state
state_open "$SFILE" || { echo "demo-cluster-recover: $SDIR is refused, nothing was read from it or done: $STATE_WHY"; exit 2; }
if state_owner_alive; then echo "demo-cluster-recover: the demo that wrote $SFILE is still running (pid ${CST[DEMO_PID]}); its own teardown will run"; exit 2; fi
# The control host named in the state file, reached the way the demo reaches it.
CTL_SSH=${CST[CTL_SSH]}
MUTLOG=${CST[MUTLOG]:-}
# The dead run's ssh connection to the control host, if it is still open (ControlPersist
# keeps it for ten minutes), and its socket directory.
OLD_SOCK=${CST[CTL_SOCK_DIR]:-}
W=/tmp SINCE=now VERSION=""
ok() { echo "  PASS $*"; }
no() { echo "  FAIL $*"; }
step() { echo "-- $*"; }
# shellcheck source=scripts/lib-install-demo.sh
. "$(dirname "$0")/lib-install-demo.sh"
# Again, after lib-install-demo.sh, as the demo sources them: lib-cluster.sh's ctl_note is
# the one that writes the list of commands that changed the control host.
# shellcheck source=scripts/lib-cluster.sh
. "$(dirname "$0")/lib-cluster.sh"
trap 'ctl_close' EXIT
echo "== demo-cluster-recover: $SDIR (control host $CTL_SSH)"
ctl_note "# demo-cluster-recover.sh $SDIR"
if cluster_teardown "$SFILE"; then
  # state_load accepted this value only as /tmp/flame-ctl.<letters and digits>.
  if [ -n "$OLD_SOCK" ] && [ -d "$OLD_SOCK" ] && [ ! -L "$OLD_SOCK" ]; then
    ssh -o BatchMode=yes -o "ControlPath=$OLD_SOCK/%C" -O exit "$CTL_SSH" >/dev/null 2>&1; rm -rf -- "$OLD_SOCK"
  fi
  echo "RECOVERY: DONE (nothing of the run is left on either host)"; exit 0
fi
echo "RECOVERY: INCOMPLETE"; exit 1
