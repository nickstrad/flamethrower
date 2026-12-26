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
#
# The file is read by root and names things root then removes, so it is trusted only
# where nobody but root could have written it, and it is never executed:
#   - the state root is /var/lib/flamethrower-demo/cluster; it and its parent are
#     directories owned by the effective user with mode 0700, and each run's directory
#     likewise; the state file is a regular file of that user, mode 0600 or less, one link;
#   - every component of the path, from / down, is looked at with lstat before anything
#     is created, listed, read or removed: a symbolic link, another owner, or a directory
#     that group or others can write to refuses the whole path. A root that already exists
#     and fails this is refused, never chmod-ed or chown-ed into shape;
#   - the file is lines of KEY=VALUE, KEY from the list below, VALUE from a plain
#     alphabet with no quoting, read by state_load one line at a time. Nothing in this
#     repository passes a state file to `source`, `.` or `eval`.
# shellcheck shell=bash
# shellcheck disable=SC2015,SC2016,SC2029,SC2034,SC2094,SC2153,SC2154  # the house `check && ok || no` idiom; ctl commands in single quotes expand on the control host; variables set here are read by the caller

CLUSTER_STATE_ROOT=${DEMO_STATE_ROOT:-/var/lib/flamethrower-demo/cluster}
CLUSTER_LOCK_DIR=${DEMO_AGENT_LOCK_DIR:-/run/lock/flamethrower-agent-cgroups}
CLUSTER_DROPIN=50-flamethrower-demo-slice.conf

# ---- the state file ----
declare -gA CST=()   # the state file last opened, KEY -> VALUE (state_open)
STATE_WHY=""         # why the last state path or file was refused
# Every key a state file may hold. A line with any other key refuses the file.
CLUSTER_STATE_KEYS=" RUNID DEMO_PID DEMO_PID_START W REL MUTLOG CTL_SSH CTL_SOCK_DIR ADDR CTL_DIR CTL_REL CPREFIX CCONF PROJECT NFT CLI_CG SLICE UNIT_0 PREFIX_0 ETC_0 STATE_0 UNIT_1 PREFIX_1 ETC_1 STATE_1 CG_0 CG_1 DID_slice DID_cli_cg DID_nft DID_ctl_dir DID_ctl_install DID_dropin_0 DID_dropin_1 DID_node_0 DID_node_1 "
# state_kv_why KEY VALUE: why KEY=VALUE may not be in a state file; nothing when it may.
# The value alphabet has no space, quote, $, backquote, parenthesis, semicolon or
# backslash, and no ".." path component: a value is used as a word in commands on both
# hosts, and must mean the same there as it reads here.
state_kv_why() {
  local LC_ALL=C k=$1 v=$2
  [[ $k =~ ^[A-Za-z0-9_]+$ ]] && [[ $CLUSTER_STATE_KEYS == *" $k "* ]] || { echo "a key that is not in the list of state keys"; return 0; }
  [[ $v =~ ^[A-Za-z0-9_@%+=:,./-]*$ ]] || { echo "the value of $k has a character outside [A-Za-z0-9_@%+=:,./-]"; return 0; }
  case "/$v/" in */../*) echo "the value of $k has a .. path component"; return 0 ;; esac
  case "$k" in
    DID_*) [ -z "$v" ] || [ "$v" = 1 ] || echo "the value of $k is neither 1 nor empty" ;;
    DEMO_PID|DEMO_PID_START) [[ $v =~ ^[0-9]+$ ]] || echo "the value of $k is not a number" ;;
    RUNID) [[ $v =~ ^[A-Za-z0-9_-]+$ ]] || echo "the value of RUNID is not a run ID" ;;
    NFT) [[ $v =~ ^flame_[a-z0-9_]+$ ]] || echo "the value of NFT is not a table name of this demo" ;;
    SLICE) [[ $v =~ ^[a-z0-9]+$ ]] || echo "the value of SLICE is not a slice name of this demo" ;;
    UNIT_?|PROJECT) [[ $v =~ ^[A-Za-z0-9_-]+$ ]] || echo "the value of $k is not a plain name" ;;
    W) [[ $v =~ ^/tmp/flamethrower-demo-cluster\.[A-Za-z0-9_-]+$ ]] || echo "the value of W is not a scratch directory of this demo" ;;
    CTL_SOCK_DIR) [ -z "$v" ] || [[ $v =~ ^/tmp/flame-ctl\.[A-Za-z0-9]+$ ]] || echo "the value of CTL_SOCK_DIR is not a socket directory of this demo" ;;
    CLI_CG) [[ $v =~ ^/sys/fs/cgroup/flamethrower/[A-Za-z0-9_-]+$ ]] || echo "the value of CLI_CG is not a cgroup of this demo" ;;
    CTL_SSH|ADDR) [ -n "$v" ] && [[ $v != -* ]] && [[ $v != */* ]] || echo "the value of $k is not a host" ;;
    *) [[ $v == /* ]] || echo "the value of $k is not an absolute path" ;;
  esac
}
# state_put FILE KEY VALUE: append one KEY=VALUE line; a later line wins. Returns 1, and
# writes nothing, for a key or value state_load would refuse. The file is made 0600.
state_put() {
  local why; why=$(state_kv_why "$2" "$3")
  [ -z "$why" ] || { echo "state_put: not recorded: $why" >&2; return 1; }
  ( umask 077; printf '%s=%s\n' "$2" "$3" >> "$1" )
}
# lstat_why PATH KIND: why PATH is not trusted, looking at PATH itself and following no
# link; nothing when it is. KIND: `above` (a directory over the state root's parent: owned
# by root or the effective user, not writable by group or others), `private` (a directory
# of the effective user, mode 0700), `file` (a regular file of the effective user that
# group and others can neither read nor write, with one link).
lstat_why() {
  local p=$1 kind=$2 s u m h t
  s=$(stat -c '%u %a %h %F' -- "$p" 2>/dev/null) || { echo "$p cannot be examined"; return 0; }
  read -r u m h t <<<"$s"
  case "$t" in "symbolic link") echo "$p is a symbolic link"; return 0 ;; esac
  case "$kind" in
    file) case "$t" in "regular file"|"regular empty file") ;; *) echo "$p is not a regular file ($t)"; return 0 ;; esac ;;
    *) [ "$t" = directory ] || { echo "$p is not a directory ($t)"; return 0; } ;;
  esac
  case "$kind" in
    above) [ "$u" = 0 ] || [ "$u" = "$EUID" ] || { echo "$p is owned by uid $u, not by root or uid $EUID"; return 0; }
           [ $(( 8#$m & 8#022 )) = 0 ] || { echo "$p (mode $m) is writable by group or others"; return 0; } ;;
    private) [ "$u" = "$EUID" ] || { echo "$p is owned by uid $u, not by the effective uid $EUID"; return 0; }
           [ "$m" = 700 ] || { echo "$p has mode $m, not 0700"; return 0; } ;;
    file) [ "$u" = "$EUID" ] || { echo "$p is owned by uid $u, not by the effective uid $EUID"; return 0; }
           [ $(( 8#$m & 8#7077 )) = 0 ] || { echo "$p (mode $m) is open to group or others"; return 0; }
           [ "$h" = 1 ] || { echo "$p has $h links"; return 0; } ;;
  esac
}
# state_root_status: look at every component of CLUSTER_STATE_ROOT, from / down. Returns
# 0 when the root exists and the whole path is trusted; 3 when the root, or its parent and
# the root, do not exist yet and everything above is trusted; 1 otherwise, with the reason
# in STATE_WHY. Nothing is created or changed.
state_root_status() {
  local LC_ALL=C root=$CLUSTER_STATE_ROOT parent p="" c why parts
  STATE_WHY=""
  [[ $root =~ ^(/[A-Za-z0-9_.-]+){2,}$ ]] || { STATE_WHY="the state root '$root' is not a plain absolute path of two or more components"; return 1; }
  case "$root/" in */./*|*/../*) STATE_WHY="the state root '$root' has a . or .. component"; return 1 ;; esac
  parent=${root%/*}
  why=$(lstat_why / above); [ -z "$why" ] || { STATE_WHY=$why; return 1; }
  IFS=/ read -ra parts <<<"${root#/}"
  for c in "${parts[@]}"; do
    p=$p/$c
    if [ ! -e "$p" ] && [ ! -L "$p" ]; then
      [ "$p" = "$parent" ] || [ "$p" = "$root" ] || { STATE_WHY="$p does not exist"; return 1; }
      return 3
    fi
    if [ "$p" = "$parent" ] || [ "$p" = "$root" ]; then why=$(lstat_why "$p" private); else why=$(lstat_why "$p" above); fi
    [ -z "$why" ] || { STATE_WHY=$why; return 1; }
  done
  return 0
}
# state_root_create: make the state root (and its parent) when absent, each by an
# exclusive mkdir with mode 0700; an existing one must already be trusted. Returns 1 with
# STATE_WHY otherwise. An untrusted root is refused as it is: nothing is adopted.
state_root_create() {
  local parent=${CLUSTER_STATE_ROOT%/*} rc
  state_root_status; rc=$?
  [ $rc != 1 ] || return 1
  if [ $rc = 3 ]; then
    if [ ! -e "$parent" ] && [ ! -L "$parent" ]; then mkdir -m 0700 -- "$parent" 2>/dev/null || { STATE_WHY="cannot create $parent"; return 1; }; fi
    if [ ! -e "$CLUSTER_STATE_ROOT" ] && [ ! -L "$CLUSTER_STATE_ROOT" ]; then mkdir -m 0700 -- "$CLUSTER_STATE_ROOT" 2>/dev/null || { STATE_WHY="cannot create $CLUSTER_STATE_ROOT"; return 1; }; fi
    state_root_status || { [ -n "$STATE_WHY" ] || STATE_WHY="$CLUSTER_STATE_ROOT is not there after creating it"; return 1; }
  fi
  return 0
}
# state_root_entries: every entry of the (trusted) state root, one path a line, whatever
# its name or kind: each is a run that has not finished its teardown, or something that
# should not be there. Call only after state_root_status returned 0.
state_root_entries() {
  local e
  for e in "$CLUSTER_STATE_ROOT"/* "$CLUSTER_STATE_ROOT"/.[!.]* "$CLUSTER_STATE_ROOT"/..?*; do
    if [ -e "$e" ] || [ -L "$e" ]; then echo "$e"; fi
  done
}
# state_load FILE: read FILE into the array CST, one KEY=VALUE line at a time, a later
# line winning. Returns 1 with STATE_WHY for a line that is not KEY=VALUE, a key outside
# CLUSTER_STATE_KEYS, a value state_kv_why refuses, a RUNID that is not the directory's
# name, a REL that is not the directory's own rel/, or a file without RUNID, DEMO_PID,
# DEMO_PID_START and CTL_SSH. The reason names the line and the key, never the value.
state_load() {
  local f=$1 line k v n=0 why dir
  dir=$(dirname "$f"); STATE_WHY=""; CST=()
  while IFS= read -r line || [ -n "$line" ]; do
    n=$((n + 1))
    [ $n -le 500 ] || { STATE_WHY="$f has more than 500 lines"; CST=(); return 1; }
    case "$line" in *=*) ;; *) STATE_WHY="$f line $n is not KEY=VALUE"; CST=(); return 1 ;; esac
    k=${line%%=*} v=${line#*=}
    why=$(state_kv_why "$k" "$v")
    [ -z "$why" ] || { STATE_WHY="$f line $n: $why"; CST=(); return 1; }
    CST[$k]=$v
  done < "$f"
  for k in RUNID DEMO_PID DEMO_PID_START CTL_SSH; do
    [ -n "${CST[$k]:-}" ] || { STATE_WHY="$f has no $k"; CST=(); return 1; }
  done
  [ "${CST[RUNID]}" = "$(basename "$dir")" ] || { STATE_WHY="$f: its RUNID is not the name of its directory"; CST=(); return 1; }
  [ -z "${CST[REL]:-}" ] || [ "${CST[REL]}" = "$dir/rel" ] || { STATE_WHY="$f: its REL is not $dir/rel"; CST=(); return 1; }
  return 0
}
# state_open FILE: the one way a state file is read. FILE must be
# CLUSTER_STATE_ROOT/<run>/state; the state root's whole path, the run's directory and the
# file are checked with lstat (state_root_status, lstat_why) and only then is the file
# parsed (state_load) into CST. Returns 1 with the reason in STATE_WHY, having read
# nothing of an untrusted file.
state_open() {
  local LC_ALL=C f=$1 dir name why
  CST=(); STATE_WHY=""
  dir=${f%/state}
  [ "$dir/state" = "$f" ] && [ "${dir%/*}" = "$CLUSTER_STATE_ROOT" ] || { STATE_WHY="$f is not <run>/state directly under the state root $CLUSTER_STATE_ROOT"; return 1; }
  name=${dir##*/}
  [[ $name =~ ^[A-Za-z0-9_-]+$ ]] || { STATE_WHY="the directory name of $f is not a run ID"; return 1; }
  state_root_status || { [ -n "$STATE_WHY" ] || STATE_WHY="the state root $CLUSTER_STATE_ROOT does not exist"; return 1; }
  why=$(lstat_why "$dir" private); [ -z "$why" ] || { STATE_WHY=$why; return 1; }
  why=$(lstat_why "$f" file); [ -z "$why" ] || { STATE_WHY=$why; return 1; }
  state_load "$f"
}
# proc_start PID: the process's start time in clock ticks since boot (with the PID, an
# identity that a reused PID does not share); empty when there is no such process.
proc_start() { awk '{print $22}' "/proc/$1/stat" 2>/dev/null; }
# state_owner_alive: the shell that wrote the state file last opened (CST) is still running.
state_owner_alive() { [ -n "${CST[DEMO_PID]:-}" ] && [ -n "${CST[DEMO_PID_START]:-}" ] && [ "$(proc_start "${CST[DEMO_PID]}")" = "${CST[DEMO_PID_START]}" ]; }

# nft_table_gone NAME: 0 when `nft list tables` ran and shows no `table inet NAME`; 1 when
# it shows one; 2 when nft itself failed, which says nothing about the table (its message
# is in NFT_ERR). Only 0 is "the table is not there".
nft_table_gone() {
  local out
  NFT_ERR=""
  out=$(nft list tables 2>&1) || { NFT_ERR=$(head -1 <<<"$out"); return 2; }
  if grep -qx "table inet $1" <<<"$out"; then return 1; fi
  return 0
}
# nft_tables_like PREFIX: sets NFT_LIKE to the inet tables whose name starts with PREFIX,
# on one line. Returns 2 when nft failed (NFT_ERR), so that silence from a failed nft is
# not "none". Call it directly, not in $( ), or the two variables are lost.
nft_tables_like() {
  local out
  NFT_ERR="" NFT_LIKE=""
  out=$(nft list tables 2>&1) || { NFT_ERR=$(head -1 <<<"$out"); return 2; }
  NFT_LIKE=$(grep "^table inet $1" <<<"$out" | tr '\n' ' ')
  return 0
}

# ctl_dir_claim SFILE CTL_DIR RUNID: make the run's directory on the control host by an
# exclusive mkdir and write the run's ID inside it (the marker the teardown asks for
# before it removes anything there). The intent, DID_ctl_dir, is recorded first. When the
# command does not return 0 the directory may exist all the same (the reply can be lost
# after the mkdir ran), so the intent is cleared only on proof that nothing was made: a
# second command that ran and reported the path absent. In every other case the intent
# stays and the teardown looks at the marker. Returns 1 when the directory was not claimed.
ctl_dir_claim() {
  local sfile=$1 dir=$2 run=$3 seen
  state_put "$sfile" DID_ctl_dir 1 || return 1
  ctl_note "mkdir $dir && echo $run > $dir/.demo-cluster-run"
  if ctl "mkdir $dir && echo $run > $dir/.demo-cluster-run"; then return 0; fi
  seen=$(ctl "if [ -e $dir ] || [ -L $dir ]; then echo there; else echo absent; fi" 2>/dev/null)
  if [ "$seen" = absent ]; then state_put "$sfile" DID_ctl_dir ""; echo "  the control host answered that $dir does not exist: nothing was made there"
  else echo "  could not see that $dir is absent on the control host (answer: '${seen:-none}'): the run keeps its claim on it, and the teardown will look for its marker"; fi
  return 1
}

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
# `control` it does everything, and prints this host's part only where something is wrong.
# The state file is opened with state_open: an untrusted path or a file that does not
# parse is refused and nothing is done. Prints PASS and FAIL lines. Returns 0 only when
# everything is verified gone; only then are the state directory (state file, the release
# with the uninstallers, the uninstall logs) and the scratch directory removed. Otherwise
# both stay, nothing that a retry needs has been deleted, and the same call can be made
# again. Safe to call at any point of a run and any number of times.
cluster_teardown() {
  local sfile=$1 phase=${2:-all}
  ( bad=0 quiet=""
    [ "$phase" = control ] && quiet=1
    t_ok() { [ -n "$quiet" ] || echo "  PASS $*"; }
    t_no() { echo "  FAIL $*"; bad=1; }
    state_open "$sfile" || { echo "  FAIL the state file is refused, nothing was read from it or done: $STATE_WHY"; exit 1; }
    sdir=${sfile%/state}
    RUNID=${CST[RUNID]} W=${CST[W]:-} REL=${CST[REL]:-} MUTLOG=${CST[MUTLOG]:-} CTL_SSH=${CST[CTL_SSH]}
    CTL_DIR=${CST[CTL_DIR]:-} CTL_REL=${CST[CTL_REL]:-} CPREFIX=${CST[CPREFIX]:-} CCONF=${CST[CCONF]:-} PROJECT=${CST[PROJECT]:-}
    NFT=${CST[NFT]:-} CLI_CG=${CST[CLI_CG]:-} SLICE=${CST[SLICE]:-}
    # 1. The nftables table first: it holds the drop rule of the link cut, and the
    #    uninstalls below need the link. It passes only when nft listed the tables and the
    #    table is not among them: an nft that fails has shown nothing, and the state stays.
    if [ -n "${CST[DID_nft]:-}" ]; then
      nft_table_gone "$NFT"; trc=$?
      if [ $trc = 1 ]; then
        nft delete table inet "$NFT" || echo "  nft delete table inet $NFT failed"
        nft_table_gone "$NFT"; trc=$?
      fi
      case $trc in
        0) t_ok "this host: nft list tables ran and shows no table inet $NFT (the dial record and the cut's drop rule)" ;;
        1) t_no "nftables table inet $NFT is still on this host" ;;
        *) t_no "nft could not list the tables on this host ($NFT_ERR): table inet $NFT, with the cut's drop rule, may still be there" ;;
      esac
    fi
    # 2. The nodes, by their manifests, with the release kept in the state directory.
    nodes_left=""
    for i in 1 0; do
      did=${CST[DID_node_$i]:-} unit=${CST[UNIT_$i]:-} prefix=${CST[PREFIX_$i]:-} etc=${CST[ETC_$i]:-} st=${CST[STATE_$i]:-}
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
      did=${CST[DID_dropin_$i]:-} unit=${CST[UNIT_$i]:-}
      [ -n "$did" ] || continue
      d=/run/systemd/system/$unit.service.d
      rm -f -- "$d/$CLUSTER_DROPIN"; rmdir "$d" 2>/dev/null
      [ -e "$d" ] && t_no "left on this host: $d" || t_ok "this host: no $d (the run's slice drop-in)"
    done
    if [ -n "${CST[DID_slice]:-}" ]; then
      systemctl daemon-reload >/dev/null 2>&1
      if [ -z "$nodes_left" ]; then systemctl stop "$SLICE.slice" >/dev/null 2>&1; fi
      [ -e "/sys/fs/cgroup/$SLICE.slice" ] && t_no "left on this host: the slice $SLICE.slice" || t_ok "this host: no slice $SLICE.slice"
    fi
    # 4. The CLI's cgroup.
    if [ -n "${CST[DID_cli_cg]:-}" ]; then
      rmdir "$CLI_CG" 2>/dev/null
      [ -e "$CLI_CG" ] && t_no "left on this host: $CLI_CG (processes in it: $(tr '\n' ' ' < "$CLI_CG/cgroup.procs" 2>/dev/null))" || t_ok "this host: no $CLI_CG"
    fi
    # 5. The two agents' cgroup-root lock files, by the exact rule in lock_sweep. The path
    #    is the one the run recorded before it enabled the unit.
    for i in 0 1; do
      cg=${CST[CG_$i]:-}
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
    #    end found nothing of the project. A directory without the marker is never removed,
    #    empty or not: the run cannot show it made it, so it is left for a person to settle.
    if [ -n "${CST[DID_ctl_dir]:-}" ]; then
      if ! ctl true >/dev/null 2>&1; then
        t_no "cannot reach $CTL_SSH: nothing was removed there"
      else
        there=$(ctl "if [ -e $CTL_DIR ] || [ -L $CTL_DIR ]; then if [ -f $CTL_DIR/.demo-cluster-run ]; then cat $CTL_DIR/.demo-cluster-run; elif [ -d $CTL_DIR ] && [ -z \"\$(ls -A $CTL_DIR)\" ]; then echo empty; else echo unmarked; fi; else echo absent; fi")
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
          absent) ;;
          empty) t_no "$CTL_DIR on the control host is an empty directory without this run's marker: the run cannot show it made it, so it is not removed. If it is this run's, remove it there (rmdir $CTL_DIR) and run the recovery again"; urc=1 ;;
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
      # The run's directory (state_open showed it is a real directory of ours under the
      # state root), then the state root and its parent when nothing else is in them.
      rm -rf -- "$sdir"; rmdir -- "$CLUSTER_STATE_ROOT" 2>/dev/null && rmdir -- "${CLUSTER_STATE_ROOT%/*}" 2>/dev/null
    else hint; fi
    exit $bad )
}
