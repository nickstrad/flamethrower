#!/usr/bin/env bash
# shellcheck disable=SC1090,SC2317,SC2015,SC2016,SC2029,SC2034,SC2154  # the house `check && ok || no` idiom; ctl commands expand on the control host; variables come from the state file
# demo-cluster-recover.sh — finish the teardown of a `make demo-cluster` run that did not
# finish it: its shell was killed (the EXIT trap of a SIGKILLed shell never runs), an
# uninstall failed, or the control host could not be reached. Run as root on the host the
# demo ran on:
#
#   scripts/demo-cluster-recover.sh               list the runs with a teardown to finish
#   scripts/demo-cluster-recover.sh STATE_DIR     finish that run's teardown
#
# It needs nothing from the demo's shell. A run records what it is about to do in
# STATE_DIR/state (under /var/tmp/flamethrower-demo-cluster/) before doing it, and keeps
# the release, which holds both uninstallers, beside that file. This command runs the same
# teardown the demo runs (cluster_teardown in scripts/lib-cluster.sh): the nftables table
# on this host first (it holds the link cut's drop rule), the node installs by their
# manifests, the run's slice, drop-ins, cgroup and lock files, then the control plane on
# the control host and the directory the run made there. Each uninstaller's exit status is
# checked and each host inspected before anything a retry needs is deleted; when something
# is still there it says what, keeps the state and exits 1, and can be run again.
# It refuses while the shell that wrote the state file is still running.
# Exit: 0 everything of the run is verified gone; 1 something is left; 2 usage.
set -u
# shellcheck source=scripts/lib-demo.sh
. "$(dirname "$0")/lib-demo.sh"
cd "$REPO" || exit 2
[ "$(id -u)" = 0 ] || { echo "demo-cluster-recover: run as root"; exit 2; }
# shellcheck source=scripts/lib-cluster.sh
. "$(dirname "$0")/lib-cluster.sh"
if [ $# = 0 ]; then
  n=0
  for f in $(cluster_states); do
    n=$((n + 1))
    if state_owner_alive "$f"; then echo "$(dirname "$f"): its demo is still running"; else echo "$(dirname "$f"): to finish its teardown: scripts/demo-cluster-recover.sh $(dirname "$f")"; fi
  done
  [ $n = 0 ] && echo "demo-cluster-recover: no run under $CLUSTER_STATE_ROOT has a teardown to finish"
  exit 0
fi
SFILE=${1%/}; [ -d "$SFILE" ] && SFILE=$SFILE/state
[ -f "$SFILE" ] || { echo "demo-cluster-recover: no state file at $SFILE"; exit 2; }
if state_owner_alive "$SFILE"; then echo "demo-cluster-recover: the demo that wrote $SFILE is still running (pid $(sed -n 's/^DEMO_PID=//p' "$SFILE" | tail -1)); its own teardown will run"; exit 2; fi
# The control host named in the state file, reached the way the demo reaches it.
CTL_SSH=$(. "$SFILE" 2>/dev/null; echo "${CTL_SSH:-}")
MUTLOG=$(. "$SFILE" 2>/dev/null; echo "${MUTLOG:-}")
W=/tmp SINCE=now VERSION=""
ok() { echo "  PASS $*"; }
no() { echo "  FAIL $*"; }
step() { echo "-- $*"; }
[ -n "$CTL_SSH" ] || { echo "demo-cluster-recover: $SFILE names no control host"; exit 2; }
# shellcheck source=scripts/lib-install-demo.sh
. "$(dirname "$0")/lib-install-demo.sh"
# Again, after lib-install-demo.sh, as the demo sources them: lib-cluster.sh's ctl_note is
# the one that writes the list of commands that changed the control host.
# shellcheck source=scripts/lib-cluster.sh
. "$(dirname "$0")/lib-cluster.sh"
trap 'ctl_close' EXIT
echo "== demo-cluster-recover: $(dirname "$SFILE") (control host $CTL_SSH)"
ctl_note "# demo-cluster-recover.sh $(dirname "$SFILE")"
# The dead run's ssh connection to the control host, if it is still open (ControlPersist
# keeps it for ten minutes), and its socket directory.
OLD_SOCK=$(. "$SFILE" 2>/dev/null; echo "${CTL_SOCK_DIR:-}")
if cluster_teardown "$SFILE"; then
  case "$OLD_SOCK" in /tmp/flame-ctl.*)
    if [ -d "$OLD_SOCK" ]; then ssh -o BatchMode=yes -o "ControlPath=$OLD_SOCK/%C" -O exit "$CTL_SSH" >/dev/null 2>&1; rm -rf -- "$OLD_SOCK"; fi ;;
  esac
  echo "RECOVERY: DONE (nothing of the run is left on either host)"; exit 0
fi
echo "RECOVERY: INCOMPLETE"; exit 1
