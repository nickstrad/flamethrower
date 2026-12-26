#!/usr/bin/env bash
# shellcheck disable=SC1090,SC2317,SC2015,SC2016,SC2029,SC2034  # the house `check && ok || no` idiom; ctl commands in single quotes expand on the control host; variables read by the sourced library
# demo-cluster-lab-agent.sh — the staged leg of the cluster demo (PLAN.md D40): an agent on
# the control host itself, so that a job runs there and its result is read from this host.
#
#   make demo-cluster-lab-agent   (CLUSTER_CTL_SSH=user@host CLUSTER_CTL_ADDR=address)
#
# It is its own target and its own verdict: `make demo-cluster` neither runs it nor counts
# it. This script is a read-only probe and nothing else. It reads, over ssh, what the
# control host has today (who the login user is, whether /dev/kvm is there, whether a node
# installed by root is present), changes nothing on either host, grants nothing, prints no
# command that grants anything, and always ends
#   VERDICT: PENDING (agent on the control host: ...)
# There is no "prerequisites met" half: the leg that would install a node there and run a
# job on it is not written, and has never run in any form.
#
# What the leg waits for is the owner's: an agent runs as root (the jailer needs it), so a
# node on that host is installed by its administrator, as root, from a release directory
# that root owns (docs/runbook.md, "Add a node"), or by another bounded method the owner
# approves. That is the owner's gate; nothing in this repository opens it.
#
# Parameters: DEMO_CTL_SSH, DEMO_CTL_ADDR, as in scripts/demo-cluster.sh.
set -u
# shellcheck source=scripts/lib-demo.sh
. "$(dirname "$0")/lib-demo.sh"
cd "$REPO" || exit 2
CTL_SSH=${DEMO_CTL_SSH:-}; ADDR=${DEMO_CTL_ADDR:-}
if [ -z "$CTL_SSH" ] || [ -z "$ADDR" ]; then echo "demo-cluster-lab-agent: set DEMO_CTL_SSH (user@host) and DEMO_CTL_ADDR"; exit 2; fi
W=/tmp SINCE=now VERSION=""
ok() { echo "  PASS $*"; }
no() { echo "  FAIL $*"; }
step() { echo "-- $*"; }
# shellcheck source=scripts/lib-install-demo.sh
. "$(dirname "$0")/lib-install-demo.sh"
trap 'ctl_close' EXIT
echo "== demo-cluster-lab-agent: an agent on the control host $CTL_SSH ($ADDR) — the staged leg of PLAN.md D40 (a read-only probe)"

step "what the control host has today (read only; nothing is changed, on either host)"
CTL_USER=$(ctl 'id -un')
[ -n "$CTL_USER" ] || { echo "demo-cluster-lab-agent: cannot reach $CTL_SSH over ssh (BatchMode)"; exit 2; }
echo "  login user: $CTL_USER (uid $(ctl 'id -u'); groups: $(ctl 'id -nG'))"
echo "  /dev/kvm: $(ctl 'ls -l /dev/kvm 2>&1 | head -1')"
node=$(ctl 'if [ -f /opt/flamethrower/.install-manifest-node ] && [ "$(stat -c %U /opt/flamethrower)" = root ]; then echo "present, owned by root; flame-agent.service is $(systemctl is-active flame-agent.service 2>/dev/null)"; else echo absent; fi')
echo "  a node installed by root under /opt/flamethrower: $node"
cat <<EOT
  This leg is the owner's gate. An agent runs as root, so a node on $CTL_SSH is installed
  by that host's administrator, as root, from a release directory that root owns
  (docs/runbook.md, "Add a node"), or by another bounded method the owner approves.
  This target grants nothing, installs nothing and prints no command that would.
  The check of a job on that node (submitted from this host, run there) is not written.
EOT
case "$node" in
  present*) echo "VERDICT: PENDING (agent on the control host: a node installed by root is there, and the leg that runs a job on it is not written)" ;;
  *) echo "VERDICT: PENDING (agent on the control host: no node installed by root on $CTL_SSH; that install is the owner's to make, or to approve a bounded method for)" ;;
esac
exit 0
