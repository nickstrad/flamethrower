# lib-cluster.sh — what scripts/demo-cluster.sh, scripts/demo-cluster-recover.sh and
# agent_work/scripts/demo-cluster-selftest.sh share: the run's state file, the teardown
# that all three run, and the judgments the demo's oracle makes, written as functions so
# the selftest can hold each to a case it must fail. Source it after lib-demo.sh and
# lib-install-demo.sh (it calls `ctl`).
#
# The state file. A run writes <state root>/<run id>/state before it changes anything,
# and one DID_<step>=1 line before each step that changes a host. The teardown reads only
# that file: it removes what the file says the run did, checks each thing is gone, and
# deletes the file (with the release kept beside it, which holds the uninstallers) only
# when every check passed. So a run whose shell was killed, or whose uninstall failed,
# leaves the file and the means to finish: scripts/demo-cluster-recover.sh.
# shellcheck shell=bash
# shellcheck disable=SC1090,SC2015,SC2016,SC2029,SC2034,SC2094,SC2153,SC2154  # state files are sourced by path; the house `check && ok || no` idiom; ctl commands in single quotes expand on the control host; state-file variables are set by sourcing the state file

CLUSTER_STATE_ROOT=${DEMO_STATE_ROOT:-/var/tmp/flamethrower-demo-cluster}
CLUSTER_LOCK_DIR=${DEMO_AGENT_LOCK_DIR:-/run/lock/flamethrower-agent-cgroups}
CLUSTER_DROPIN=50-flamethrower-demo-slice.conf

# ---- the state file ----
# state_put FILE KEY VALUE: one KEY=VALUE line, quoted for `source`; a later line wins.
state_put() { printf '%s=%q\n' "$2" "$3" >> "$1"; }
# proc_start PID: the process's start time in clock ticks since boot (with the PID, an
# identity that a reused PID does not share); empty when there is no such process.
proc_start() { awk '{print $22}' "/proc/$1/stat" 2>/dev/null; }
# state_owner_alive FILE: the shell that wrote FILE is still running.
state_owner_alive() {
  ( . "$1" 2>/dev/null || exit 1
    [ -n "${DEMO_PID:-}" ] && [ -n "${DEMO_PID_START:-}" ] && [ "$(proc_start "$DEMO_PID")" = "$DEMO_PID_START" ] )
}
# cluster_states: the state files of runs that have not finished their teardown.
cluster_states() { ls -d "$CLUSTER_STATE_ROOT"/*/state 2>/dev/null; }

# ctl_note TEXT: one line in the run's list of commands that changed the control host
# (MUTLOG), with the time. A run prints this list; the report quotes it.
ctl_note() { [ -n "${MUTLOG:-}" ] || return 0; mkdir -p "$(dirname "$MUTLOG")" 2>/dev/null; echo "$(date -u +%Y-%m-%dT%H:%M:%SZ) $*" >> "$MUTLOG"; }

# ---- inspecting the control host ----
# ctl_inspect PREFIX CONFDIR PROJECT [PATH-OR-PORT...]: what of an install is on the control
# host, one item a line: PREFIX, control.env, the user units and their enable links, the
# Compose project's containers, volumes and networks, each extra absolute path that
# exists, and each extra number that is a listening TCP port. The last line is
# "inspected-ok" only when every command ran: an ssh that failed, or a Docker that did not
# answer, gives no such line, and the caller must not read the silence as "clean".
ctl_inspect() {
  local prefix=$1 conf=$2 project=$3 paths="" ports="" a; shift 3
  for a in "$@"; do case "$a" in /*) paths="$paths $a" ;; *) ports="$ports $a" ;; esac; done
  ctl "u=\$HOME/.config/systemd/user
       for p in $prefix $conf/control.env \$u/flamed.service \$u/flamed-stack.service \$u/default.target.wants/flamed.service \$u/default.target.wants/flamed-stack.service$paths; do
         if [ -e \"\$p\" ] || [ -L \"\$p\" ]; then echo \"\$p\"; fi; done
       docker ps -a --filter label=com.docker.compose.project=$project --format 'container {{.Names}}' || exit 9
       docker volume ls --filter label=com.docker.compose.project=$project --format 'volume {{.Name}}' || exit 9
       docker network ls --filter label=com.docker.compose.project=$project --format 'network {{.Name}}' || exit 9
       if [ -n \"$ports\" ]; then l=\$(ss -Hltn) || exit 9; for p in $ports; do echo \"\$l\" | awk -v p=\":\$p\" '{n=split(\$4,a,\":\"); if (\":\" a[n] == p) print \"listening \" \$4}'; done; fi
       echo inspected-ok"
}
# inspect_ok OUTPUT: the inspection ran to its end. inspect_found OUTPUT: what it found.
inspect_ok() { [ "$(tail -n 1 <<<"$1")" = inspected-ok ]; }
inspect_found() { grep -vx 'inspected-ok' <<<"$1" | grep . || true; }

# ---- this host ----
# attempt_cgroups UNIT_CGROUP: the attempt cgroups under an agent unit's cgroup. The unit
# runs `flame-agent --cgroup-root self`, which makes agent-<node name> under the unit's
# cgroup and one attempt-<id> under that (cmd/flame-agent/main_linux.go, cgroup.Open).
attempt_cgroups() { find "$1" -mindepth 2 -maxdepth 2 -type d -path '*/agent-*/attempt-*' 2>/dev/null; }

# lock_name CGROUP_ROOT: the lock file agent.LockCgroupRoot takes for that cgroup root.
lock_name() { printf '%s' "$1" | sha256sum | cut -c1-16; }
# lock_sweep CGROUP_ROOT: remove the cgroup-root lock file of one of this run's agents.
# The directory is shared by every agent of every checkout, so the rule is exact. The file
# is removed only when all of these hold: its name is the one the agent derives from
# CGROUP_ROOT (which carries this run's node name, unique to the run); its content is that
# path and nothing else; the cgroup root no longer exists (the agent that held it is
# gone, and no agent can be started on it without the unit this run uninstalled); and a
# non-blocking exclusive flock on it succeeds, which is held while it is unlinked.
# Prints "removed FILE", "absent FILE", or "kept FILE: why" (and returns 1 for kept).
lock_sweep() {
  local root=$1 f
  f=$CLUSTER_LOCK_DIR/$(lock_name "$root").lock
  [ -e "$f" ] || { echo "absent $f"; return 0; }
  [ "$(cat "$f" 2>/dev/null)" = "$root" ] || { echo "kept $f: its content is not $root"; return 1; }
  [ ! -e "$root" ] || { echo "kept $f: the cgroup $root still exists"; return 1; }
  if flock -n -x "$f" rm -f -- "$f"; then echo "removed $f"; return 0; fi
  echo "kept $f: another process holds its lock"; return 1
}

# cli_wrapper FILE CGROUP MARKER REAL...: write FILE, a command that puts itself in CGROUP
# and then runs the first REAL that is executable with its arguments. If it cannot join the
# cgroup it does not run the command: it appends a line to MARKER and exits 125. The dial
# check counts what processes in CGROUP dialed, so a call outside it would be a dial the
# check never saw.
cli_wrapper() {
  local file=$1 cg=$2 marker=$3 r; shift 3
  { echo '#!/usr/bin/env bash'
    printf 'if ! echo $$ 2>/dev/null > %q; then echo "$(date +%%s) %s $*" >> %q; echo "demo: cannot join %s; not running: $*" >&2; exit 125; fi\n' "$cg/cgroup.procs" "$(basename "$file")" "$marker" "$cg"
    for r in "$@"; do printf '[ -x %q ] && exec %q "$@"\n' "$r" "$r"; done
    echo 'echo "demo: no executable to run" >&2; exit 126'
  } > "$file" && chmod 0755 "$file"
}

# unit_ident UNIT: "<main pid>:<its start time>:<NRestarts>" of a system unit. The same
# string before and after means the same process, never restarted in between.
unit_ident() {
  local p; p=$(systemctl show -p MainPID --value "$1.service" 2>/dev/null)
  echo "${p:-0}:$(proc_start "${p:-0}"):$(systemctl show -p NRestarts --value "$1.service" 2>/dev/null)"
}

# ---- judgments ----
# cut_judge IDENT0_BEFORE IDENT0_AFTER IDENT1_BEFORE IDENT1_AFTER ACTIVE0_RC ACTIVE1_RC
#           SESSION0_BEFORE SESSION0_AFTER SESSION1_BEFORE SESSION1_AFTER FENCE_LINES:
# what is wrong with "both agents rode out the cut as the same processes and registered
# again", one problem a line; nothing when it holds. A new session ID alone does not show
# it: an agent that crashed and was restarted by systemd also registers a new session.
cut_judge() {
  local i
  for i in 0 1; do
    local b=$1 a=$2; shift 2
    case "$b" in 0:*|:*|*::*|"") echo "agent $i had no running main process before the cut ($b)" ;; esac
    [ "$b" = "$a" ] || echo "agent $i is not the process it was before the cut (pid:start:restarts $b -> $a): it was restarted, not reconnected"
  done
  [ "$1" = 0 ] || echo "node 0 was not ACTIVE again within the wait"
  [ "$2" = 0 ] || echo "node 1 was not ACTIVE again within the wait"
  shift 2
  for i in 0 1; do
    [ -n "$1" ] || echo "node $i had no session ID before the cut"
    [ -n "$2" ] || echo "node $i has no session ID after the cut"
    if [ -n "$1" ] && [ "$1" = "$2" ]; then echo "node $i kept session $1: it never registered again"; fi
    shift 2
  done
  [ "${1:-0}" -ge 1 ] 2>/dev/null || echo "no self-fencing line in the cut agent's journal between the cut and the restore"
}

# cache_judge PHASE IMG_BYTES S3_IN_BYTES STAT_BEFORE STAT_AFTER: what is wrong with a
# cache claim, one problem a line. PHASE cold: the image's files were absent before
# (STAT_BEFORE empty), are there after, and at least IMG_BYTES arrived from the store.
# PHASE warm: the files are the same files (same inode, time and size) and less than
# 1 MiB arrived from the store, so the image did not cross the link a second time. A job
# that merely succeeded says neither.
cache_judge() {
  local phase=$1 img=$2 in=$3 before=$4 after=$5
  case "$phase" in
    cold)
      [ -z "$before" ] || echo "the image was already in the agent's cache before the first job: $before"
      [ -n "$after" ] || echo "the image is not in the agent's cache after the first job"
      [ "$in" -ge "$img" ] 2>/dev/null || echo "only $in bytes arrived from the store during the first job; the image is $img" ;;
    warm)
      [ -n "$before" ] && [ "$before" = "$after" ] || echo "the cached files changed during the second job: '$before' -> '$after'"
      [ "$in" -lt 1048576 ] 2>/dev/null || echo "$in bytes arrived from the store during the second job: the image was transferred again" ;;
  esac
}

# ---- teardown ----
# node_left UNIT PREFIX ETC STATE SLICE: what of a node install is on this host.
node_left() {
  local unit=$1 p
  for p in "$2" "$3" "$4" "/etc/systemd/system/$unit.service" "/etc/systemd/system/multi-user.target.wants/$unit.service" \
    "/sys/fs/cgroup/$5.slice/$unit.service" "/sys/fs/cgroup/system.slice/$unit.service"; do
    if [ -e "$p" ] || [ -L "$p" ]; then echo "$p"; fi
  done
  if systemctl is-active -q "$unit.service" 2>/dev/null; then echo "unit $unit.service is active"; fi
  return 0
}

# cluster_teardown STATEFILE [nodes|control]: undo what the state file says its run did, on
# both hosts, and check each thing is gone. With `nodes` it does this host's part only and
# keeps the state (the demo looks at the control plane between the two halves); with
# `control` it does everything, and prints this host's part only where something is wrong. Prints PASS and FAIL lines. Returns 0 only when everything
# is verified gone; only then are the state directory (state file, the release with the
# uninstallers, the uninstall logs) and the scratch directory removed. Otherwise both
# stay, nothing that a retry needs has been deleted, and the same call can be made again.
# Safe to call at any point of a run and any number of times.
cluster_teardown() {
  local sfile=$1 phase=${2:-all}
  ( bad=0 quiet=""
    [ "$phase" = control ] && quiet=1
    t_ok() { [ -n "$quiet" ] || echo "  PASS $*"; }
    t_no() { echo "  FAIL $*"; bad=1; }
    # shellcheck disable=SC1090
    . "$sfile" || exit 1
    sdir=$(dirname "$sfile")
    # 1. The nftables table first: it holds the drop rule of the link cut, and the
    #    uninstalls below need the link.
    if [ -n "${DID_nft:-}" ]; then
      if nft list table inet "$NFT" >/dev/null 2>&1; then nft delete table inet "$NFT"; fi
      if nft list tables 2>/dev/null | grep -qx "table inet $NFT"; then t_no "nftables table inet $NFT is still on this host"
      else t_ok "this host: no nftables table inet $NFT (the dial record and the cut's drop rule)"; fi
    fi
    # 2. The nodes, by their manifests, with the release kept in the state directory.
    nodes_left=""
    for i in 1 0; do
      eval "did=\${DID_node_$i:-} unit=\$UNIT_$i prefix=\$PREFIX_$i etc=\$ETC_$i st=\$STATE_$i cg=\${CG_$i:-}"
      [ -n "$did" ] || continue
      if [ -f "$prefix/.install-manifest-node" ]; then
        "$REL/install-node.sh" --uninstall --prefix "$prefix" > "$sdir/uninstall-node-$i.log" 2>&1; rc=$?
        sed 's/^/  | /' "$sdir/uninstall-node-$i.log"; quiet=""
        [ $rc = 0 ] && t_ok "install-node.sh --uninstall --prefix $prefix exited 0" \
          || t_no "install-node.sh --uninstall --prefix $prefix exited $rc ($sdir/uninstall-node-$i.log)"
      fi
      left=$(node_left "$unit" "$prefix" "$etc" "$st" "$SLICE" | tr '\n' ' ')
      if [ -z "$left" ]; then t_ok "this host: no prefix, configuration, state directory, unit, enable link or cgroup of $unit"
      else t_no "left of $unit on this host: $left"; nodes_left=1; fi
    done
    # 3. The slice drop-ins this run wrote, then the slice (only once no node is in it).
    for i in 1 0; do
      eval "did=\${DID_dropin_$i:-} unit=\$UNIT_$i"
      [ -n "$did" ] || continue
      d=/run/systemd/system/$unit.service.d
      rm -f -- "$d/$CLUSTER_DROPIN"; rmdir "$d" 2>/dev/null
      [ -e "$d" ] && t_no "left on this host: $d" || t_ok "this host: no $d (the run's slice drop-in)"
    done
    if [ -n "${DID_slice:-}" ]; then
      systemctl daemon-reload >/dev/null 2>&1
      if [ -z "$nodes_left" ]; then systemctl stop "$SLICE.slice" >/dev/null 2>&1; fi
      [ -e "/sys/fs/cgroup/$SLICE.slice" ] && t_no "left on this host: the slice $SLICE.slice" || t_ok "this host: no slice $SLICE.slice"
    fi
    # 4. The CLI's cgroup.
    if [ -n "${DID_cli_cg:-}" ]; then
      rmdir "$CLI_CG" 2>/dev/null
      [ -e "$CLI_CG" ] && t_no "left on this host: $CLI_CG (processes in it: $(tr '\n' ' ' < "$CLI_CG/cgroup.procs" 2>/dev/null))" || t_ok "this host: no $CLI_CG"
    fi
    # 5. The two agents' cgroup-root lock files, by the exact rule in lock_sweep.
    for i in 0 1; do
      eval "cg=\${CG_$i:-}"
      [ -n "$cg" ] && [ -z "$nodes_left" ] || continue
      if r=$(lock_sweep "$cg"); then t_ok "this host: cgroup-root lock of agent $i: $r"; else t_no "this host: cgroup-root lock of agent $i: $r"; fi
    done
    hint() {
      echo "  the teardown is not finished. Kept: $sdir (state, the release with the uninstallers, logs)."
      echo "  Fix what is named above, then run: scripts/demo-cluster-recover.sh $sdir"
    }
    if [ "$phase" = nodes ]; then [ $bad = 0 ] || hint; exit $bad; fi
    [ "$phase" = control ] && { quiet=""; [ $bad = 0 ] && t_ok "this host: still nothing of the run (checked again)"; }
    # 6. The control host. Nothing is deleted there unless this run's marker says the
    #    directory is this run's, the uninstaller exited 0 and an inspection that ran to its
    #    end found nothing of the project.
    if [ -n "${DID_ctl_dir:-}" ]; then
      if ! ctl true >/dev/null 2>&1; then
        t_no "cannot reach $CTL_SSH: nothing was removed there"
      else
        there=$(ctl "if [ -e $CTL_DIR ]; then if [ -f $CTL_DIR/.demo-cluster-run ]; then cat $CTL_DIR/.demo-cluster-run; elif [ -z \"\$(ls -A $CTL_DIR)\" ]; then echo empty; else echo unmarked; fi; else echo absent; fi")
        urc=0
        case "$there" in
          "$RUNID")
            if ctl "[ -f $CPREFIX/.install-manifest-control ]"; then
              ctl_note "$CTL_REL/install-control.sh --user --prefix $CPREFIX --uninstall --purge"
              ctl "$CTL_REL/install-control.sh --user --prefix $CPREFIX --uninstall --purge" > "$sdir/uninstall-control.log" 2>&1; urc=$?
              sed 's/^/  | /' "$sdir/uninstall-control.log"
              [ $urc = 0 ] && t_ok "install-control.sh --user --uninstall --purge exited 0 on the control host" \
                || t_no "install-control.sh --user --uninstall --purge exited $urc on the control host ($sdir/uninstall-control.log)"
            fi ;;
          empty) ctl_note "rmdir $CTL_DIR"; ctl "rmdir $CTL_DIR" ;;
          absent) ;;
          *) t_no "$CTL_DIR on the control host is not marked as this run's (marker: '$there'); not touched"; urc=1 ;;
        esac
        ins=$(ctl_inspect "$CPREFIX" "$CCONF" "$PROJECT")
        if ! inspect_ok "$ins"; then t_no "the control host could not be inspected (ssh or Docker failed): nothing more was removed there"
        elif [ -n "$(inspect_found "$ins")" ]; then t_no "left on the control host: $(inspect_found "$ins" | tr '\n' ' ')($CTL_DIR, with the release and its uninstaller, is kept)"
        elif [ $urc = 0 ]; then
          t_ok "the control host: no install prefix, control.env, user unit, enable link, container, volume or network of project $PROJECT"
          if [ "$there" = "$RUNID" ]; then ctl_note "rm -rf -- $CTL_DIR"; ctl "rm -rf -- $CTL_DIR"; fi
          [ "$(ctl "[ -e $CTL_DIR ] || [ -e $CCONF/control.env ] || echo gone")" = gone ] && t_ok "the control host: no $CTL_DIR (the copied release, the Compose binary, the audit's files)" \
            || t_no "left on the control host: $CTL_DIR"
        fi
      fi
    fi
    if [ $bad = 0 ]; then
      if [ -s "${MUTLOG:-}" ]; then echo "  every command of this run that changed the control host ($MUTLOG):"; sed 's/^/  : /' "$MUTLOG"; fi
      # Only paths of the shapes this run made: a state file is data, not a licence.
      case "$W" in /tmp/flamethrower-demo-cluster.*) if [ -n "${DEMO_KEEP:-}" ]; then echo "  kept $W"; else rm -rf -- "$W"; fi ;; esac
      case "$sdir" in "$CLUSTER_STATE_ROOT"/?*) rm -rf -- "$sdir"; rmdir "$CLUSTER_STATE_ROOT" 2>/dev/null ;; esac
    else hint; fi
    exit $bad )
}
