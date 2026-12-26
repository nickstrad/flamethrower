# lib-install-demo.sh — the steps scripts/demo-install.sh and scripts/demo-cluster.sh share:
# building and unpacking a release, reaching the control host (a local unprivileged user,
# or another machine over ssh), installing the control plane there with install-control.sh
# --user and checking what it wrote, and the leftover check after an uninstall. Source it
# after lib-demo.sh.
#
# The caller sets, before calling anything here:
#   W          scratch directory on this host
#   CTL_SSH    ssh destination of the control host; empty: this host, as $CTL_USER
#   CTL_USER   (local form) the unprivileged user; CTL_UID and CTL_HOME once it exists
#   SINCE      journal reads start here ("YYYY-MM-DD HH:MM:SS UTC")
#   VERSION    the release version being built
# and defines ok, no and step (PASS line, FAIL line setting FAIL=1, step heading).
# shellcheck shell=bash
# shellcheck disable=SC2015,SC2016,SC2029,SC2034,SC2153  # the house `check && ok || no` idiom; ctl commands in single quotes expand on the control host; variables set here are read by the caller

# ---- the control host ----
# ctl CMD: run CMD (a bash command line) on the control host as the control-plane user, in
#   its home directory, with the user manager's bus reachable.
# ctl_copy SRC DEST: copy a local file to DEST (absolute, or relative to that home).
# ctl_journal UNIT: the user unit's log since $SINCE, message text only.
if [ -n "${CTL_SSH:-}" ]; then
  # One connection for the whole run (ControlMaster): a tailnet handshake per command
  # would add seconds to every check. ctl_close ends it. The socket gets a short directory
  # of its own: a Unix socket path is at most 107 bytes, and ssh adds 17 to "%C"'s 40
  # while it connects, which a scratch directory with a long name overruns.
  CTL_SOCK_DIR=$(mktemp -d /tmp/flame-ctl.XXXXXX)
  CTL_SSH_OPTS=(-o BatchMode=yes -o ConnectTimeout=15 -o ControlMaster=auto -o "ControlPath=$CTL_SOCK_DIR/%C" -o ControlPersist=600)
  ctl() { ssh "${CTL_SSH_OPTS[@]}" "$CTL_SSH" "bash -c $(printf '%q' "export XDG_RUNTIME_DIR=/run/user/\$(id -u); cd ~ && $*")"; }
  ctl_copy() { scp -q "${CTL_SSH_OPTS[@]}" "$1" "$CTL_SSH:$2"; }
  ctl_journal() { ctl "journalctl --user -q -u $1 -o cat --since '$SINCE'"; }
  ctl_close() { ssh "${CTL_SSH_OPTS[@]}" -O exit "$CTL_SSH" >/dev/null 2>&1; rm -rf "$CTL_SOCK_DIR"; }
else
  ctl() {
    runuser -u "$CTL_USER" -- env -i HOME="$CTL_HOME" USER="$CTL_USER" LOGNAME="$CTL_USER" PATH=/usr/local/bin:/usr/bin:/bin \
      XDG_RUNTIME_DIR="/run/user/$CTL_UID" DBUS_SESSION_BUS_ADDRESS="unix:path=/run/user/$CTL_UID/bus" bash -c "cd ~ && $*"
  }
  ctl_copy() { case "$2" in /*) install -o "$CTL_USER" -m 0644 "$1" "$2" ;; *) install -o "$CTL_USER" -m 0644 "$1" "$CTL_HOME/$2" ;; esac; }
  ctl_journal() { journalctl -q _UID="$CTL_UID" _SYSTEMD_USER_UNIT="$1" -o cat --since "$SINCE" 2>/dev/null; }
  ctl_close() { :; }
fi

# ctl_note TEXT: called with each command that changes the control host, before it runs.
# Nothing here; scripts/lib-cluster.sh (sourced after this file by the cluster demo)
# replaces it with one that keeps the list.
ctl_note() { :; }

# ---- the release ----
# release_build DIST VERSION UNPACK: scripts/build-release.sh into DIST, then the tarball
# unpacked into UNPACK. Sets TGZ. Returns 1 when no tarball came out.
release_build() {
  local dist=$1 version=$2 unpack=$3
  DIST=$dist VERSION=$version scripts/build-release.sh 2>&1 | sed 's/^/  /'
  TGZ=$dist/flamethrower-$version-linux-amd64.tar.gz
  [ -f "$TGZ" ] || return 1
  mkdir -p "$unpack" && tar -xzf "$TGZ" -C "$unpack" --strip-components=1
}
# release_check DIR VERSION: the files a release must hold, and its stamp.
release_check() {
  local f v
  for f in bin/flame bin/flamed bin/flame-agent bin/flame-init bin/flame-stack pins.env compose/compose.yaml \
    deploy/systemd/flame-agent.service deploy/systemd/flamed.service deploy/systemd/user/flamed.service \
    deploy/systemd/control.env.example deploy/systemd/agent.env.example install-node.sh install-control.sh docs/runbook.md; do
    [ -e "$1/$f" ] || no "release lacks $f"
  done
  v=$("$1/bin/flame-agent" --version); [[ "$v" == *"$2"* ]] && ok "binaries stamped: $v" || no "flame-agent --version: $v"
}
# ctl_put_release TGZ DIR: the tarball copied to the control host and unpacked into DIR
# (absolute there). The tarball is removed again; DIR stays.
ctl_put_release() {
  ctl_note "mkdir -p $2"; ctl "mkdir -p $2" || return 1
  ctl_note "scp $(basename "$1") to $2.tgz"; ctl_copy "$1" "$2.tgz" || return 1
  ctl_note "tar -xzf $2.tgz -C $2 --strip-components=1 && rm -f $2.tgz"
  ctl "tar -xzf $2.tgz -C $2 --strip-components=1 && rm -f $2.tgz"
}

# ---- the control plane ----
# control_install REL FLAGS: runs REL/install-control.sh --user FLAGS on the control host
# and checks what it left: exit 0, control.env 0600 with two generated tokens and no
# development password, both units active, both stores healthy, flamed migrated then served
# $VERSION. Needs CENV (control.env's path there) and PROJECT. Sets API and JOIN.
# Returns 1 when the installer failed (the caller stops).
control_install() {
  local rel=$1 flags=$2 s h
  ctl_note "$rel/install-control.sh --user $flags"
  if ctl "$rel/install-control.sh --user $flags" > "$W/ctl-install.log" 2>&1; then ok "install-control.sh --user exited 0"; sed 's/^/  | /' "$W/ctl-install.log"
  else no "install-control.sh --user failed"; sed 's/^/  | /' "$W/ctl-install.log"; return 1; fi
  ctl "stat -c '%a %U' $CENV" | grep -q '^600 ' && ok "control.env is mode 0600, owned by $(ctl "stat -c %U $CENV")" || no "control.env mode: $(ctl "stat -c '%a %U' $CENV")"
  API=$(ctl "sed -n 's/^FLAME_API_TOKEN=//p' $CENV"); JOIN=$(ctl "sed -n 's/^FLAME_JOIN_TOKEN=//p' $CENV")
  [ ${#API} = 64 ] && [ ${#JOIN} = 64 ] && [ "$API" != "$JOIN" ] && ok "generated tokens: two distinct 32-byte values" || no "tokens not generated as expected"
  grep -q flame-dev <(ctl "cat $CENV") && no "control.env carries a development password" || ok "no development password in control.env"
  ctl 'systemctl --user is-active flamed.service flamed-stack.service' | tr '\n' ' ' | grep -qx 'active active ' \
    && ok "flamed.service and flamed-stack.service active (systemctl --user)" || no "units: $(ctl 'systemctl --user is-active flamed.service flamed-stack.service' | tr '\n' ' ')"
  for s in postgres seaweedfs; do
    h=$(ctl "docker ps --filter label=com.docker.compose.project=$PROJECT --filter label=com.docker.compose.service=$s --format '{{.Status}}'")
    [[ "$h" == *healthy* ]] && ok "$PROJECT $s: $h" || no "$PROJECT $s: '$h'"
  done
  ctl_journal flamed.service | grep -m1 '"flamed serving"' | grep -q "\"version\":\"$VERSION\"" \
    && ok "the unit migrated, then flamed $VERSION served" || no "no 'flamed serving' line with version $VERSION"
  ctl_journal flamed.service | grep -q 'schema migrated' && ok "flamed migrate ran before serve (ExecStartPre)" || no "no 'schema migrated' in the unit's log"
  return 0
}
# ctl_listeners PORT: the addresses listening on PORT on the control host, space separated.
ctl_listeners() { ctl "ss -Hltn 'sport = :$1'" | awk '{print $4}' | sort | tr '\n' ' '; }

# ctl_left PREFIX CONFDIR PROJECT: what an uninstall left on the control host, one item a
# line (paths, containers, volumes, networks); empty when nothing is left.
ctl_left() {
  ctl "for p in $1 $2/control.env \$HOME/.config/systemd/user/flamed.service \$HOME/.config/systemd/user/flamed-stack.service \
         \$HOME/.config/systemd/user/default.target.wants/flamed.service \$HOME/.config/systemd/user/default.target.wants/flamed-stack.service; do
         if [ -e \"\$p\" ] || [ -L \"\$p\" ]; then echo \"\$p\"; fi; done
       docker ps -a --filter label=com.docker.compose.project=$3 --format 'container {{.Names}}'
       docker volume ls --filter label=com.docker.compose.project=$3 --format 'volume {{.Name}}'
       docker network ls --filter label=com.docker.compose.project=$3 --format 'network {{.Name}}'"
}

# ---- the CLI on the node ----
# NFLAME is the installed flame binary; FLAME_URL and FLAME_API_TOKEN are exported.
# job_state ID: the state word of `flame job get` (its first line is "job <id>  <STATE> ...").
job_state() { "$NFLAME" job get "$1" 2>/dev/null | head -1 | grep -oE 'PENDING|RUNNING|SUCCEEDED|FAILED|CANCELLED' | head -1; }
# node_state NAME: the STATE column of `flame node ls` for the node named NAME (columns:
# NAME NODE ARCH VERSION STATE ...).
node_state() { "$NFLAME" node ls 2>/dev/null | awk -v n="$1" '$1==n {print $5}' | head -1; }
# node_row NAME VERSION: the node named NAME is listed ACTIVE with agent VERSION.
node_row() { "$NFLAME" node ls 2>/dev/null | awk -v n="$1" -v v="$2" '$1==n && $4==v && $5=="ACTIVE" {f=1} END {exit !f}'; }
# node_active NAME VERSION: wait up to 30 s for node_row.
node_active() {
  local _
  for _ in $(seq 1 150); do node_row "$1" "$2" && return 0; sleep 0.2; done
  return 1
}
