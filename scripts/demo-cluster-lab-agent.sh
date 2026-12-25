#!/usr/bin/env bash
# shellcheck disable=SC2317,SC2016,SC2015,SC2029  # trap-called cleanup; ctl commands in single quotes expand on the control host; the house `check && ok || no` idiom
# demo-cluster-lab-agent.sh — the staged leg of the cluster demo (PLAN.md D40): an agent on
# the control host itself, so that a job runs there and its result is read from this host.
#
#   make demo-cluster-lab-agent   (CLUSTER_CTL_SSH=user@host CLUSTER_CTL_ADDR=address)
#
# It is its own target and its own verdict: `make demo-cluster` neither runs it nor counts
# it. An agent needs KVM and root (the jailer, the system unit). On nickstradlab the login
# user has neither: it is not in the kvm group and has no passwordless sudo. This script
# checks both over ssh, changes nothing when either is missing, and prints
#   VERDICT: PENDING (agent on the control host: ...)
# with the commands that grant them. Only someone with root there can run those.
#
# With both in place it runs the leg: copy the release, install the control plane as that
# user (install-control.sh --user), install a node on the same host with `sudo -n
# FLAME_JOIN_TOKEN=... FLAME_API_TOKEN=... install-node.sh` against the advertised address, push the image from there, submit one
# job from this host, require that it ran on that node and that its extracted output is
# right, uninstall both, check nothing is left. THAT HALF HAS NEVER RUN (2026-12-25: the
# access does not exist); it is written against the installers' interfaces as
# demo-cluster.sh uses them, and its first run is its test.
#
# Parameters: DEMO_CTL_SSH, DEMO_CTL_ADDR, DEMO_CTL_DIR, DEMO_PROJECT and the DEMO_*_PORT
# variables, as in scripts/demo-cluster.sh.
set -u
# shellcheck source=scripts/lib-demo.sh
. "$(dirname "$0")/lib-demo.sh"
cd "$REPO" || exit 2
CTL_SSH=${DEMO_CTL_SSH:-}; ADDR=${DEMO_CTL_ADDR:-}
if [ -z "$CTL_SSH" ] || [ -z "$ADDR" ]; then echo "demo-cluster-lab-agent: set DEMO_CTL_SSH (user@host) and DEMO_CTL_ADDR"; exit 2; fi
FAIL=0
ok() { echo "  PASS $*"; }
no() { echo "  FAIL $*"; FAIL=1; }
step() { echo "-- $*"; }
PROJECT=${DEMO_PROJECT:-flamethrower-cluster}
FD_PORT=${DEMO_FLAMED_PORT:-37700} S3_PORT=${DEMO_S3_PORT:-37333}
PG_PORT=${DEMO_PG_PORT:-37432} MX_PORT=${DEMO_METRICS_PORT:-37791}
COMPOSE_BIN=${DEMO_COMPOSE_BIN:-/usr/libexec/docker/cli-plugins/docker-compose}
URL=http://$ADDR:$FD_PORT
W=$(mktemp -d /tmp/flamethrower-demo-cluster-lab-agent.XXXXXX)
VERSION=$(git describe --tags --always --dirty 2>/dev/null || echo devel)
SINCE=$(date -u '+%Y-%m-%d %H:%M:%S UTC')
# shellcheck source=scripts/lib-install-demo.sh
. "$(dirname "$0")/lib-install-demo.sh"
INSTALLED=""
cleanup() {
  local rc=$?
  if [ -n "$INSTALLED" ]; then
    ctl "[ -f /opt/flamethrower/.install-manifest-node ] && sudo -n $CTL_REL/install-node.sh --uninstall" >/dev/null 2>&1
    ctl "[ -f $CPREFIX/.install-manifest-control ] && $CTL_REL/install-control.sh --user --prefix $CPREFIX --uninstall --purge; rm -rf -- $CTL_DIR" >/dev/null 2>&1
  fi
  ctl_close; rm -rf "$W"; exit "$rc"
}
trap cleanup EXIT
echo "== demo-cluster-lab-agent: an agent on the control host $CTL_SSH ($ADDR) — the staged leg of PLAN.md D40"

step "prerequisites on the control host (read only)"
CTL_USER=$(ctl 'id -un'); CTL_HOME=$(ctl 'printf %s "$HOME"')
[ -n "$CTL_USER" ] || { echo "demo-cluster-lab-agent: cannot reach $CTL_SSH over ssh (BatchMode)"; exit 2; }
missing=()
kvm=$(ctl 'ls -l /dev/kvm 2>&1 | head -1')
if ctl 'test -r /dev/kvm && test -w /dev/kvm'; then ok "$CTL_USER can open /dev/kvm ($kvm)"
else echo "  MISSING $CTL_USER cannot open /dev/kvm ($kvm; groups: $(ctl 'id -nG'))"; missing+=("KVM for $CTL_USER"); fi
NODE_SH=$CTL_HOME/${DEMO_CTL_DIR:-flamethrower}/rel/install-node.sh
if ctl "sudo -n -l $NODE_SH" >/dev/null 2>&1; then ok "$CTL_USER may run $NODE_SH as root without a prompt (sudo -n -l)"
else echo "  MISSING $CTL_USER may not run $NODE_SH as root without a prompt (sudo -n -l: $(ctl "sudo -n -l $NODE_SH" 2>&1 | head -1))"; missing+=("root for the node install"); fi
if [ ${#missing[@]} -gt 0 ]; then
  cat <<EOT
  Nothing was changed on $CTL_SSH. To make this leg runnable, someone with root there runs:
    sudo usermod -aG kvm $CTL_USER            # KVM for the user; log in again for it to apply
    echo '$CTL_USER ALL=(root) NOPASSWD:SETENV: $NODE_SH' | sudo tee /etc/sudoers.d/flamethrower-node
                                             # root for the node installer only, with the two tokens in its
                                             # environment; remove the file afterwards
  then, from this checkout on this host:
    make demo-cluster-lab-agent CLUSTER_CTL_SSH=$CTL_SSH CLUSTER_CTL_ADDR=$ADDR
  Or by hand, as root on $CTL_SSH with a control plane running (docs/runbook.md, "Add a node"):
    FLAME_JOIN_TOKEN=<join token> FLAME_API_TOKEN=<api token> ./install-node.sh --control-url http://$ADDR:<port>
EOT
  echo "VERDICT: PENDING (agent on the control host: $(printf '%s and ' "${missing[@]}" | sed 's/ and $//') missing on $CTL_SSH; commands above)"
  exit 0
fi

# ---- never run: see the header ----
CTL_DIR=$CTL_HOME/${DEMO_CTL_DIR:-flamethrower}
CTL_REL=$CTL_DIR/rel CPREFIX=$CTL_DIR/install CCONF=$CTL_HOME/.config/flamethrower CENV=$CCONF/control.env
busy=$(ctl "for p in $CTL_DIR $CCONF /opt/flamethrower /etc/flamethrower; do [ -e \"\$p\" ] && echo \"\$p\"; done")
[ -z "$busy" ] || { echo "demo-cluster-lab-agent: the control host is not clean ($(tr '\n' ' ' <<<"$busy")); refusing to touch it"; exit 2; }
step "1. release, control plane (user mode) and a node (root) on $CTL_SSH"
release_build "$W/dist" "$VERSION" "$W/rel" || { no "no release tarball"; verdict 1; exit 1; }
INSTALLED=1
ctl "mkdir $CTL_DIR" && ctl_put_release "$TGZ" "$CTL_REL" || { no "could not copy the release"; verdict 1; exit 1; }
COMPOSE_FLAG=""
if ! ctl 'docker compose version' >/dev/null 2>&1; then
  ctl_copy "$COMPOSE_BIN" "$CTL_DIR/docker-compose" && ctl "chmod 0755 $CTL_DIR/docker-compose" && COMPOSE_FLAG="--compose-bin $CTL_DIR/docker-compose"
fi
control_install "$CTL_REL" "--prefix $CPREFIX --project $PROJECT --pg-port $PG_PORT --s3-bind $ADDR --s3-port $S3_PORT --listen $ADDR:$FD_PORT --metrics-listen 127.0.0.1:$MX_PORT $COMPOSE_FLAG" || { verdict 1; exit 1; }
NNAME=lab-agent-$$
if ctl "sudo -n FLAME_JOIN_TOKEN=$JOIN FLAME_API_TOKEN=$API $CTL_REL/install-node.sh --control-url $URL --node-name $NNAME --set FLAME_VCPUS=2 --set FLAME_MEM_MIB=1024" > "$W/node-install.log" 2>&1; then
  ok "install-node.sh exited 0 on the control host: $(grep -m1 'VERDICT' "$W/node-install.log")"
else no "install-node.sh failed on the control host"; tail -15 "$W/node-install.log" | sed 's/^/  | /'; fi
export FLAME_URL=$URL FLAME_API_TOKEN=$API
NFLAME=$W/rel/bin/flame
node_active "$NNAME" "$VERSION" && ok "node $NNAME is ACTIVE" || no "node $NNAME did not join"
step "2. a job submitted from this host runs on the control host's node"
ctl "FLAME_URL=$URL FLAME_API_TOKEN=$API /opt/flamethrower/bin/flame image push demo:v1 /opt/flamethrower/images/x86_64" >/dev/null 2>&1 || no "image push on the control host"
J=$("$NFLAME" job submit --image demo:v1 -- sh -c 'uname -n > out/host; echo lab > out/who' 2>&1 >/dev/null | sed -n 's/^job_id //p' | head -1)
timeout 240 "$NFLAME" job wait "$J" >/dev/null 2>&1
"$NFLAME" job result "$J" --extract "$W/out" >/dev/null 2>&1
nid=$("$NFLAME" node ls --json | jq -r --arg n "$NNAME" '.[] | select(.name==$n) | .node_id')
ran=$("$NFLAME" job get "$J" --json | jq -r '.attempts[0].node_id')
[ "$(job_state "$J")" = SUCCEEDED ] && [ "$(cat "$W/out/who" 2>/dev/null)" = lab ] && [ -n "$nid" ] && [ "$ran" = "$nid" ] \
  && ok "job $J SUCCEEDED on node $NNAME ($nid); its output read from this host says who=lab" || no "job $J: $(job_state "$J"), ran on $ran (the control host's node is $nid)"
step "3. uninstall both; nothing left"
ctl "sudo -n $CTL_REL/install-node.sh --uninstall" 2>&1 | tail -2 | sed 's/^/  | /'
ctl "$CTL_REL/install-control.sh --user --prefix $CPREFIX --uninstall --purge" 2>&1 | tail -2 | sed 's/^/  | /'
left="$(ctl_left "$CPREFIX" "$CCONF" "$PROJECT")$(ctl "rm -rf -- $CTL_DIR; for p in $CTL_DIR $CCONF /opt/flamethrower /etc/flamethrower /etc/systemd/system/flame-agent.service; do [ -e \"\$p\" ] && echo \"\$p\"; done")"
INSTALLED=""
[ -z "$left" ] && ok "nothing left on the control host" || no "left on the control host: $(tr '\n' ' ' <<<"$left")"
verdict $FAIL; exit $FAIL
