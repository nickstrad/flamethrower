#!/usr/bin/env bash
# shellcheck disable=SC2317,SC2016,SC2015,SC2012,SC2029,SC2030,SC2031,SC2001  # trap-called cleanup; ctl commands in single quotes expand on the control host; the house `check && ok || no` idiom (ok and no always succeed); ls over unit names; subshell-scoped tokens on purpose
# demo-cluster.sh — Flamethrower on two hosts (PLAN.md D40, section 4.2; survey item N1).
# The control plane (flamed, Postgres, SeaweedFS) is installed from a release on a second
# host, as an unprivileged user there; two agents are installed from the same release on
# this host, as root. Everything between them crosses the network. Run as root on vm-1:
#
#   make demo-cluster            (CLUSTER_CTL_SSH=user@host CLUSTER_CTL_ADDR=address)
#
# It needs a second host, so it is not in the gate and not in CI.
#
# Steps: 0 this host's observation points, before anything can dial: a slice for the two
# agent units, a cgroup for the CLI, and an nftables table that records what each dials;
# 1 build a release; 2 copy it to the control host; 3 install-control.sh --user
# there, flamed and the S3 endpoint bound to and advertised on DEMO_CTL_ADDR; 4 `flame
# preflight --remote` from this host before any agent exists, then install-node.sh
# (verify, preflight, enable) for the first agent; 5 `flame image push` across the link,
# timed, then a job on a cold cache and one on a warm cache, timed; 6 a job with an input
# file whose console is followed live with `flame job logs -f`, its result fetched and
# extracted; 7 a second agent joins; 8 the node running a job is drained, finishes it and
# leaves; 9 the agent running a job is killed with SIGKILL by its recorded PID, and the job
# is run again and finishes; 10 flamed is killed in the middle of a job, its unit restarts
# it, and the job finishes on its first attempt; 11 the link is cut for longer than the
# session TTL with a rule added on this host (the control host's network is not touched):
# flamed fences both nodes, each agent kills its VM by itself, and when the link is back
# both register again, as the same processes, and the job gets its one result; 12 the
# oracle; 13 both sides are uninstalled and both hosts are checked for leftovers.
#
# Oracle (docs/knowledge/demo-oracles.md, "Cluster"):
#   - the control host's own `flame debug audit --blobs --expect` (run there, against its
#     Postgres and bucket) passes: every job terminal, one result each, the expected output
#     digest; the job count equals the jobs submitted;
#   - the cache: the image's two files are absent from the first agent's cache before the
#     first job and present after it, with the image's bytes having arrived from the store;
#     the second job runs from the same files and no second image crosses the link;
#   - addresses: control.env advertises DEMO_CTL_ADDR for flamed and S3; every signed URL
#     flamed hands out on the routes the CLI uses (blob PUT, blob GET, a result's output,
#     outcome and log segments) names DEMO_CTL_ADDR and the S3 port; and what was dialed,
#     as far as it was observed by the nftables table this run adds on this host: every new
#     connection from the agents' slice (both units, from before the first start, through
#     every restart) and from the CLI's cgroup (every CLI and curl call of the harness; a
#     call that cannot join the cgroup is not made, and fails the run) went to
#     DEMO_CTL_ADDR on flamed's port or the S3 port; and no process on this host dialed
#     either port number on another address. Not observed by cgroup: install-node.sh's own
#     preflight and downloads, and the harness's ssh;
#   - the agents' processes hold no listening socket at each instant sampled (after each
#     install and each leg), and no new IPv4 flow from DEMO_CTL_ADDR reached this host
#     while the table was up (nothing dials a node);
#   - on the control host flamed and S3 listen on DEMO_CTL_ADDR only and Postgres and the
#     metrics on loopback only; Postgres' port refuses a connection from this host while
#     flamed's accepts one; nothing of this host dialed Postgres' port;
#   - the link cut: both agents are the processes they were before it (main PID, its start
#     time, NRestarts), both nodes are ACTIVE again with new sessions, and the self-fence
#     line is in the journal of this cut;
#   - before the uninstall: no VMM, attempt directory or attempt cgroup under either agent
#     (looked for at <unit cgroup>/agent-<node>/attempt-*);
#     after it: no file, unit, drop-in, state, cgroup, slice, lock file, VMM or nftables
#     table of the run on this host, and on the control host no file, unit, container,
#     volume or network of the run; its listening sockets, containers, running user
#     services, k3s unit and (when the user can list them) running pods are what they were
#     before the run. Kept on purpose: the download cache on this host (DEMO_CACHE) and the
#     images pulled on the control host.
# Negative legs: a listener planted in a scratch process is seen by the listening-socket
# check; a dial to loopback planted in the CLI's cgroup makes the dial check fail; a
# connection opened from the control host to this host is counted; the audit with one wrong
# digest fails; an empty attempt cgroup planted under an agent is found; the re-register
# judgment fails for a restarted agent and the warm-cache judgment for a second transfer;
# a file planted in a throwaway prefix under the run's scratch directory is found by the
# leftover check (before the teardown; the real prefix is never used for it).
# A leg that did not run prints PENDING and the verdict is then PENDING, never PASS.
#
# Parameters (environment):
#   DEMO_CTL_SSH       ssh destination of the control host (required; an unprivileged user
#                      in the docker group with a lingering user systemd)
#   DEMO_CTL_ADDR      the address of that host that this one dials (required; a tailnet
#                      address). flamed and S3 bind and advertise it.
#   DEMO_CTL_DIR       directory under that user's home for the release and the install
#                      [flamethrower]; must not exist, and is removed at the end
#   DEMO_PROJECT       Compose project there [flamethrower-cluster]
#   DEMO_FLAMED_PORT, DEMO_S3_PORT, DEMO_PG_PORT, DEMO_METRICS_PORT [37700 37333 37432 37791]
#   DEMO_COMPOSE_BIN   a docker-compose v2 binary on this host, copied to the control host
#                      when its Docker has no Compose plugin [this host's plugin]
#   DEMO_CACHE         download cache kept between runs [/var/tmp/flamethrower-install-cache]
#   DEMO_CUT_SECONDS   how long the link stays cut [16; the session TTL is 10]
#   DEMO_KEEP=1        keep the scratch directory
#   DEMO_EVIDENCE_DIR  keep the control host's before and after snapshots and the list of
#                      commands that changed it (lab-mutations.log) there
#
#   DEMO_RUN_ID        the run's ID, HHMMSS_<number> [made here]; the detached launcher
#                      (agent_work/scripts/run-demo-cluster.sh) sets it, so that it can
#                      finish this run's teardown and no other's
#
# If this shell is killed, or its teardown cannot finish, nothing is lost: the run's state
# is in /var/lib/flamethrower-demo/cluster/<run>/ (root's, mode 0700 all the way; see
# scripts/lib-cluster.sh) and scripts/demo-cluster-recover.sh finishes the teardown from it
# (the nftables table with the cut's drop rule first).
set -u
# shellcheck source=scripts/lib-demo.sh
. "$(dirname "$0")/lib-demo.sh"
cd "$REPO" || exit 2
[ "$(id -u)" = 0 ] || { echo "demo-cluster: run as root (the node install is root's)"; exit 2; }
CTL_SSH=${DEMO_CTL_SSH:-}; ADDR=${DEMO_CTL_ADDR:-}
if [ -z "$CTL_SSH" ] || [ -z "$ADDR" ]; then echo "demo-cluster: set DEMO_CTL_SSH (user@host) and DEMO_CTL_ADDR (the address this host dials)"; exit 2; fi
case "$ADDR" in 127.*|localhost|0.0.0.0) echo "demo-cluster: DEMO_CTL_ADDR=$ADDR is not another host's address; make demo-install is the one-host demo"; exit 2 ;; esac
FAIL=0; PENDING=""
ok() { echo "  PASS $*"; }
no() { echo "  FAIL $*"; FAIL=1; }
pend() { echo "  PENDING $*"; PENDING="${PENDING:+$PENDING; }$1"; }
step() { echo "-- $*"; }
measure() { echo "  MEASURE $*"; }
PROJECT=${DEMO_PROJECT:-flamethrower-cluster}
FD_PORT=${DEMO_FLAMED_PORT:-37700} S3_PORT=${DEMO_S3_PORT:-37333}
PG_PORT=${DEMO_PG_PORT:-37432} MX_PORT=${DEMO_METRICS_PORT:-37791}
COMPOSE_BIN=${DEMO_COMPOSE_BIN:-/usr/libexec/docker/cli-plugins/docker-compose}
CACHE=${DEMO_CACHE:-/var/tmp/flamethrower-install-cache}
CUT=${DEMO_CUT_SECONDS:-16}
URL=http://$ADDR:$FD_PORT
W=$(mktemp -d /tmp/flamethrower-demo-cluster.XXXXXX); chmod 0755 "$W"
RUNID=${DEMO_RUN_ID:-$(date -u +%H%M%S)_$$}
[[ $RUNID =~ ^[0-9]{6}_[0-9]+$ ]] || { echo "demo-cluster: DEMO_RUN_ID=$RUNID is not HHMMSS_<number>"; rmdir "$W"; exit 2; }
EVID=${DEMO_EVIDENCE_DIR:-}
VERSION=$(git describe --tags --always --dirty 2>/dev/null || echo devel)
SINCE=$(date -u '+%Y-%m-%d %H:%M:%S UTC')
NN=cluster-$RUNID
# The two agents: the default install (what a node install is) and a second instance
# beside it, with its own prefix, configuration directory, unit and state directory.
A_UNIT=(flame-agent flame-agent-2)
A_PREFIX=(/opt/flamethrower /opt/flamethrower-2)
A_ETC=(/etc/flamethrower /etc/flamethrower-2)
A_STATE=(/var/lib/flamethrower/agent /var/lib/flamethrower/flame-agent-2)
A_NAME=("$NN-1" "$NN-2")
A_NODE=("" "")
NFT=flame_cluster_$$
CLI_CG=/sys/fs/cgroup/flamethrower/cluster-$$-cli
# Both agent units are placed in one slice of this run's, started before either is
# installed: the nftables rule that records what the agents dial names the slice, so it
# exists before an agent's first process does and stays through every restart of a unit
# (a unit's own cgroup is made anew at each start).
SLICE=flamecluster$$
# The CLI, as the harness runs it: a wrapper that joins the CLI's cgroup first and does not
# run the command when it cannot. It runs the installed CLI once a node is installed, and
# the release's copy of the same binary before that.
NFLAME=$W/cli/flame
FLAME=$NFLAME   # lib-demo.sh helpers (tree_sha) use the same CLI
echo "== demo-cluster: control plane on $CTL_SSH ($ADDR), agents on $(hostname) (run $RUNID, scratch $W)"

# shellcheck source=scripts/lib-install-demo.sh
. "$(dirname "$0")/lib-install-demo.sh"
# shellcheck source=scripts/lib-cluster.sh
. "$(dirname "$0")/lib-cluster.sh"
SDIR=$CLUSTER_STATE_ROOT/$RUNID SFILE=$CLUSTER_STATE_ROOT/$RUNID/state
REL=$SDIR/rel   # the unpacked release: kept with the state file, it holds the uninstallers
MUTLOG=${EVID:-$SDIR}/lab-mutations.log
CTL_HOME=$(ctl 'printf %s "$HOME"')
case "$CTL_HOME" in /*) ;; *) echo "demo-cluster: cannot reach $CTL_SSH over ssh (BatchMode)"; ctl_close; rm -rf "$W"; exit 2 ;; esac
CTL_DIR=$CTL_HOME/${DEMO_CTL_DIR:-flamethrower}
CTL_REL=$CTL_DIR/rel CPREFIX=$CTL_DIR/install CCONF=$CTL_HOME/.config/flamethrower
CENV=$CCONF/control.env CBIN=$CPREFIX/bin
CSTACK="$CPREFIX/bin/flame-stack --env $CENV"
TORN_DOWN=""
did() { state_put "$SFILE" "DID_$1" 1; }   # written before the step it names

# ---- helpers ----
ids_dev() { docker ps -a --filter label=com.docker.compose.project=flamethrower --format '{{.ID}} {{.Names}}' | sort |
  while read -r id n; do echo "$id $n $(docker inspect -f '{{.State.StartedAt}}' "$id")"; done; }
fc_digests() { sha256sum /opt/lab-firecracker/releases/*/* /usr/local/bin/firecracker 2>/dev/null; }
now() { date +%s.%N; }
since() { awk -v a="$1" -v b="$(now)" 'BEGIN{printf "%.1f", b-a}'; }
# nflame ARGS: the CLI through its wrapper ($NFLAME, see above), so the nftables table below
# records every address it dials. The shared helpers in lib-install-demo.sh (node_active,
# node_row, job_state) call $NFLAME too, so they are recorded as well.
nflame() { "$NFLAME" "$@"; }
# nwait JOB SECONDS: flame job wait, bounded.
nwait() { timeout "$2" "$NFLAME" job wait "$1" >/dev/null 2>&1; }
# in_cli CMD...: any other command in that cgroup (curl standing in for a CLI request). As
# the wrapper, it does not run the command when it cannot join the cgroup.
in_cli() { ( if ! echo "$BASHPID" 2>/dev/null > "$CLI_CG/cgroup.procs"; then echo "$(date +%s) in_cli $*" >> "$W/cg-join-failed"; exit 125; fi; exec "$@" ); }
job_state() { nflame job get "$1" 2>/dev/null | head -1 | grep -oE 'PENDING|RUNNING|SUCCEEDED|FAILED|CANCELLED' | head -1; }
submit() { nflame job submit "$@" 2>&1 >/dev/null | sed -n 's/^job_id //p' | head -1; }
# running_on JOB [SECONDS]: wait until JOB has a RUNNING attempt; print its node ID.
running_on() {
  local n _
  for _ in $(seq 1 $(( ${2:-120} * 2 ))); do
    n=$(nflame job get "$1" --json 2>/dev/null | jq -r '[.attempts[]? | select(.state=="RUNNING")][0].node_id // empty')
    [ -n "$n" ] && { echo "$n"; return 0; }
    sleep 0.5
  done
  return 1
}
attempt_states() { nflame job get "$1" --json 2>/dev/null | jq -r '[.attempts[]? | .state] | join(" ")'; }
attempts_of() { nflame job get "$1" --json 2>/dev/null | jq -r '[.attempts[]? | .state + (if .reason then "(" + .reason + ")" else "" end)] | join(" ")'; }
node_field() { nflame node ls --json 2>/dev/null | jq -r --arg n "$1" --arg f "$2" '.[] | select(.name==$n) | .[$f]' | head -1; }
idx_of_node() { local i; for i in 0 1; do [ "${A_NODE[$i]}" = "$1" ] && { echo "$i"; return 0; }; done; return 1; }
agent_log() { journalctl -q -u "$1.service" -o cat --since "$SINCE" 2>/dev/null; }
agent_log_since() { journalctl -q -u "$1.service" -o cat --since "@$2" 2>/dev/null; }
# agent_cg UNIT: the unit's cgroup directory; nothing when the unit has none (not running).
agent_cg() { local c; c=$(systemctl show -p ControlGroup --value "$1.service"); [ -n "$c" ] && echo "/sys/fs/cgroup$c"; }
agent_pids() { local u c; for u in "$@"; do c=$(agent_cg "$u"); [ -n "$c" ] && find "$c" -name cgroup.procs -exec cat {} + 2>/dev/null; done; }
# listeners_of PID...: listening TCP and bound UDP sockets held by any of the PIDs.
listeners_of() {
  local p pat=""
  for p in "$@"; do pat="$pat|pid=$p,"; done
  [ -n "$pat" ] || return 0
  ss -Hltnup 2>/dev/null | grep -E "${pat#|}" || true
}
# sample_listeners LABEL UNIT...: one sample of "the agents hold no listening socket".
LSAMPLES=0 LFOUND=""
sample_listeners() {
  local label=$1 lp ls; shift
  lp=$(agent_pids "$@" | tr '\n' ' ')
  [ -n "$lp" ] || { LFOUND="$LFOUND [$label: no agent process found]"; return; }
  # shellcheck disable=SC2086  # the PID list is split on purpose
  ls=$(listeners_of $lp)
  LSAMPLES=$((LSAMPLES + 1))
  [ -z "$ls" ] || LFOUND="$LFOUND [$label: $ls]"
}
# lab_flame ARGS: the control host's own CLI, with control.env (works while the link is cut).
lab_flame() { ctl "set -a; . $CENV; set +a; FLAME_URL=\$FLAME_ADVERTISED_URL $CBIN/flame $*"; }
lab_sql() { ctl "$CSTACK psql -qAt -c $(printf '%q' "$1")"; }
# lab_snapshot: what must be the same on the control host before and after the run.
lab_snapshot() {
  ctl 'echo "# listening sockets (tcp, and udp below the ephemeral range)"
       ss -Hltnu | awk "{split(\$5,a,\":\"); p=a[length(a)]; if (\$1==\"tcp\" || p+0 < 32768) print \$1, \$5}" | sort
       echo "# containers"; docker ps -a --format "{{.ID}} {{.Names}} {{.Image}} {{.State}}" | sort
       echo "# volumes"; docker volume ls -q | sort
       echo "# networks"; docker network ls --format "{{.Name}}" | sort
       echo "# running user services"
       for u in $(systemctl --user list-units --type=service --state=running --no-legend --plain | awk "{print \$1}" | sort); do
         echo "$u $(systemctl --user show -p MainPID -p NRestarts -p ActiveEnterTimestamp --value "$u" | tr "\n" " ")"; done
       echo "# k3s unit"; systemctl show k3s -p ActiveState -p MainPID -p NRestarts -p ActiveEnterTimestamp 2>/dev/null | tr "\n" " "; echo
       echo "# running pods (k3s, when this user can list them)"
       for k in ~/.kube/*.yaml ~/.kube/config; do
         [ -r "$k" ] && command -v k3s >/dev/null 2>&1 || continue
         k3s kubectl --kubeconfig "$k" get pods -A --field-selector=status.phase=Running --no-headers 2>/dev/null | awk "{print \$1, \$2, \$3, \$4, \$5}" | sort && break
       done'
}
# ---- the nftables table on this host: what was dialed, and the cut ----
nft_up() {
  nft -f - <<EOF
table inet $NFT {
  set agent_dials { type ipv4_addr . inet_service; flags dynamic; size 1024; }
  set cli_dials { type ipv4_addr . inet_service; flags dynamic; size 1024; }
  set ctl_ports { type inet_service; flags dynamic; size 1024; }
  set from_ctl { type inet_service; flags dynamic; size 1024; }
  counter stray { }
  counter agent_other { }
  counter cli_other { }
  counter cut_drops { }
  counter from_ctl_other { }
  counter s3_in { }
  chain out { type filter hook output priority filter; policy accept;
    ct state new meta nfproto ipv4 ip daddr != $ADDR tcp dport { $FD_PORT, $S3_PORT } counter name stray
    ct state new meta nfproto ipv6 tcp dport { $FD_PORT, $S3_PORT } counter name stray
    ct state new ip daddr $ADDR meta l4proto tcp update @ctl_ports { tcp dport counter }
    jump agents
    jump cli
    jump cut
  }
  chain agents { }
  chain cli { }
  chain cut { }
  chain in { type filter hook input priority filter; policy accept;
    ip saddr $ADDR tcp sport $S3_PORT counter name s3_in
    ct state new ip saddr $ADDR meta l4proto tcp update @from_ctl { tcp dport counter }
    ct state new ip saddr $ADDR meta l4proto != tcp counter name from_ctl_other
  }
}
EOF
}
# nft_watch CHAIN SET COUNTER LEVEL CGROUP-PATH: record new connections of processes in the
# cgroup at depth LEVEL (and everything below it). The rule names the cgroup as it exists
# when the rule is added, so both cgroups are made first: the agents' slice ($SLICE.slice,
# level 1), which outlives every restart of a unit in it, and the CLI's cgroup (level 2).
nft_watch() {
  nft add rule inet "$NFT" "$1" socket cgroupv2 level "$4" "\"$5\"" ct state new meta nfproto ipv4 meta l4proto tcp update "@$2" '{ ip daddr . tcp dport counter }' &&
  nft add rule inet "$NFT" "$1" socket cgroupv2 level "$4" "\"$5\"" ct state new meta nfproto ipv4 meta l4proto != tcp counter name "$3" &&
  nft add rule inet "$NFT" "$1" socket cgroupv2 level "$4" "\"$5\"" ct state new meta nfproto ipv6 counter name "$3"
}
nft_set() { nft list set inet "$NFT" "$1" 2>/dev/null | tr ',' '\n' | grep -oE '([0-9.]+ \. )?[0-9]+ counter packets [0-9]+' | sed -E 's/ counter packets ([0-9]+)/ x\1/; s/ \. /:/' | sort | tr '\n' ' '; }
nft_counter() { nft list counter inet "$NFT" "$1" 2>/dev/null | sed -n 's/.*packets \([0-9]*\).*/\1/p'; }
nft_bytes() { nft list counter inet "$NFT" "$1" 2>/dev/null | sed -n 's/.*bytes \([0-9]*\).*/\1/p'; }
# dials_bad SET: the addresses in SET other than the two advertised ones; empty when the
# set holds both and nothing else ("missing ..." when one was never dialed).
dials_bad() {
  local s bad="" e
  s=$(nft_set "$1")
  for e in $s; do case "${e% x*}" in "$ADDR:$FD_PORT"|"$ADDR:$S3_PORT"|x*) ;; *) bad="$bad ${e% x*}" ;; esac; done
  for e in "$ADDR:$FD_PORT" "$ADDR:$S3_PORT"; do grep -q "$e " <<<"$s " || bad="$bad missing:$e"; done
  echo "${bad# }"
}
cut_on() { nft add rule inet "$NFT" cut ip daddr "$ADDR" tcp dport "{ $FD_PORT, $S3_PORT }" counter name cut_drops drop; }
cut_off() { nft flush chain inet "$NFT" cut; }

cleanup() {
  local rc=$?
  trap - EXIT
  if [ -f "$SFILE" ] && [ -z "$TORN_DOWN" ]; then
    echo "-- teardown after an early exit"
    if ! cluster_teardown "$SFILE"; then [ "$rc" = 0 ] && rc=1; fi
  elif [ ! -f "$SFILE" ]; then
    if [ -n "${DEMO_KEEP:-}" ] && [ -d "$W" ]; then echo "  kept $W"; else rm -rf "$W"; fi
  fi
  ctl_close
  exit "$rc"
}
trap cleanup EXIT
trap 'exit 129' HUP; trap 'exit 130' INT; trap 'exit 143' TERM
finish() { # print the verdict and exit
  if [ "$FAIL" != 0 ]; then echo "VERDICT: FAIL"; exit 1; fi
  if [ -n "$PENDING" ]; then echo "VERDICT: PENDING ($PENDING)"; exit 0; fi
  echo "VERDICT: PASS"; exit 0
}

step "before: what must not change, and a clean start on both hosts"
DEV_BEFORE=$(ids_dev); FC_BEFORE=$(fc_digests)
UNITS_BEFORE=$(ls /etc/systemd/system /run/systemd/system | sort | md5sum)
VARLIB_BEFORE=$(ls -A /var/lib/flamethrower 2>/dev/null | sort | tr '\n' ' ')
# The state root: trusted all the way down (owner, mode, no link), or not there yet.
state_root_status; src=$?
[ $src != 1 ] || { echo "demo-cluster: the state root $CLUSTER_STATE_ROOT is not trusted: $STATE_WHY"; echo "  it is not used and not changed; refusing to start"; exit 2; }
old=""; [ $src != 0 ] || old=$(state_root_entries | tr '\n' ' ')
[ -z "$old" ] || { echo "demo-cluster: an earlier run has not finished its teardown: $old"; echo "  scripts/demo-cluster-recover.sh lists them and finishes one; refusing to start beside it"; exit 2; }
busy=""
for i in 0 1; do
  for p in "${A_PREFIX[$i]}" "${A_ETC[$i]}" "${A_STATE[$i]}" "/etc/systemd/system/${A_UNIT[$i]}.service" "/run/systemd/system/${A_UNIT[$i]}.service.d"; do [ -e "$p" ] && busy="$busy $p"; done
done
[ -e "/sys/fs/cgroup/$SLICE.slice" ] && busy="$busy /sys/fs/cgroup/$SLICE.slice"
[ -z "$busy" ] || { echo "demo-cluster: this host already holds a node install:$busy; refusing to touch it"; exit 2; }
# Two hosts, really: another kernel behind DEMO_CTL_SSH, and DEMO_CTL_ADDR routed off this one.
boot_here=$(cat /proc/sys/kernel/random/boot_id); boot_ctl=$(ctl 'cat /proc/sys/kernel/random/boot_id')
route=$(ip -4 route get "$ADDR" 2>/dev/null | head -1)
if [ -z "$boot_ctl" ] || [ "$boot_ctl" = "$boot_here" ]; then echo "demo-cluster: $CTL_SSH is this host (boot ID '$boot_ctl'); the cluster demo needs a second one"; exit 2; fi
case "$route" in local*|*" dev lo "*|"") echo "demo-cluster: DEMO_CTL_ADDR=$ADDR is an address of this host or has no route ($route)"; exit 2 ;; esac
# The control host must be seen to be clean: an inspection that did not run to its end
# (ssh dropped, Docker not answering) is not a clean host.
ins=$(ctl_inspect "$CPREFIX" "$CCONF" "$PROJECT" "$CTL_DIR" "$CCONF" "$FD_PORT" "$S3_PORT" "$PG_PORT" "$MX_PORT")
inspect_ok "$ins" || { echo "demo-cluster: could not inspect the control host (ssh or Docker failed there); refusing to touch it:"; sed 's/^/  /' <<<"$ins"; exit 2; }
ctl_busy=$(inspect_found "$ins")
[ -z "$ctl_busy" ] || { echo "demo-cluster: the control host is not clean; refusing to touch it:"; sed 's/^/  /' <<<"$ctl_busy"; exit 2; }
SNAP_BEFORE=$(lab_snapshot)
[ -z "$EVID" ] || { mkdir -p "$EVID" && printf '%s\n' "$SNAP_BEFORE" > "$EVID/ctl-before.txt"; }
ok "two hosts: boot ID $boot_here here, $boot_ctl on $CTL_SSH; $ADDR is routed off this host ($(sed 's/ *$//' <<<"$route"))"
ok "this host: no node install, no drop-in, no earlier run's state; $CTL_SSH (inspected): no $CTL_DIR, no $CCONF, no flamed units or enable links, no $PROJECT containers, volumes or networks, ports $FD_PORT $S3_PORT $PG_PORT $MX_PORT free"
echo "  control host before: $(grep -c . <<<"$SNAP_BEFORE") lines ($(sed -n '/^# listening/,/^# containers/p' <<<"$SNAP_BEFORE" | grep -vc '^#') sockets, $(sed -n '/^# running pods/,$p' <<<"$SNAP_BEFORE" | grep -vc '^#') running pods, $(sed -n '/^# running user services/,/^# k3s/p' <<<"$SNAP_BEFORE" | grep -vc '^#') user services)"
IMAGES_BEFORE=$(ctl "docker images --format '{{.Repository}}:{{.Tag}}' | sort" | tr '\n' ' ')

# From here the run changes things. What it is about to do goes into the state file first.
state_root_create || { echo "demo-cluster: cannot use the state root $CLUSTER_STATE_ROOT: $STATE_WHY"; exit 2; }
mkdir -m 0700 -- "$SDIR" || { echo "demo-cluster: cannot create $SDIR"; rmdir -- "$CLUSTER_STATE_ROOT" 2>/dev/null && rmdir -- "${CLUSTER_STATE_ROOT%/*}" 2>/dev/null; exit 2; }
recorded=1
for kv in "RUNID=$RUNID" "DEMO_PID=$$" "DEMO_PID_START=$(proc_start $$)" "W=$W" "REL=$REL" "MUTLOG=$MUTLOG" "CTL_SSH=$CTL_SSH" "CTL_SOCK_DIR=$CTL_SOCK_DIR" "ADDR=$ADDR" \
  "CTL_DIR=$CTL_DIR" "CTL_REL=$CTL_REL" "CPREFIX=$CPREFIX" "CCONF=$CCONF" "PROJECT=$PROJECT" "NFT=$NFT" "CLI_CG=$CLI_CG" "SLICE=$SLICE" \
  "UNIT_0=${A_UNIT[0]}" "PREFIX_0=${A_PREFIX[0]}" "ETC_0=${A_ETC[0]}" "STATE_0=${A_STATE[0]}" \
  "UNIT_1=${A_UNIT[1]}" "PREFIX_1=${A_PREFIX[1]}" "ETC_1=${A_ETC[1]}" "STATE_1=${A_STATE[1]}"; do state_put "$SFILE" "${kv%%=*}" "${kv#*=}" || recorded=""; done
# A value the state file cannot hold (a space in a path, say) stops the run here, before
# it has changed anything: the directory just made is removed again and nothing is left.
if [ -z "$recorded" ] || ! state_open "$SFILE"; then
  echo "demo-cluster: cannot record this run's state in $SFILE${STATE_WHY:+: $STATE_WHY}; nothing was changed"
  rm -rf -- "$SDIR"; rmdir -- "$CLUSTER_STATE_ROOT" 2>/dev/null && rmdir -- "${CLUSTER_STATE_ROOT%/*}" 2>/dev/null
  exit 2
fi
echo "  state of this run: $SFILE (if this shell dies: scripts/demo-cluster-recover.sh $SDIR)"

step "0. this host's observation points, before anything can dial: the agents' slice, the CLI's cgroup, the nftables table"
did slice; systemctl start "$SLICE.slice" && [ -d "/sys/fs/cgroup/$SLICE.slice" ] || { no "could not start $SLICE.slice"; finish; }
did cli_cg; mkdir -p "$CLI_CG" || { no "could not create $CLI_CG"; finish; }
mkdir -p "$W/cli" && cli_wrapper "$NFLAME" "$CLI_CG" "$W/cg-join-failed" "${A_PREFIX[0]}/bin/flame" "$REL/bin/flame" || { no "could not write the CLI wrapper"; finish; }
did nft
nft_up && nft_watch agents agent_dials agent_other 1 "$SLICE.slice" && nft_watch cli cli_dials cli_other 2 "${CLI_CG#/sys/fs/cgroup/}" \
  && ok "nftables table inet $NFT added on this host: it records every new connection from $SLICE.slice (where both agent units will run) and from the CLI's cgroup, and connections from $ADDR" \
  || { no "could not add the nftables table"; finish; }

step "1. build the release (scripts/build-release.sh)"
release_build "$W/dist" "$VERSION" "$REL" && ok "release tarball $(basename "$TGZ") ($(du -h "$TGZ" | cut -f1))" || { no "no release tarball"; finish; }
release_check "$REL" "$VERSION"

step "2. the control host: an unprivileged user, the release copied over"
u=$(ctl 'id -u'); [ -n "$u" ] && [ "$u" != 0 ] && ok "control-plane steps run as uid $u ($(ctl 'id -un')), not root" || no "control steps run as uid '$u'"
ctl 'sudo -n true' >/dev/null 2>&1 && no "the control user has passwordless sudo; this leg is meant to need none" || ok "the control user has no passwordless sudo"
ctl 'id -nG' | tr ' ' '\n' | grep -qx docker && ok "it is in the docker group; lingering $(ctl 'loginctl show-user "$(id -un)" -p Linger --value')" || no "the control user is not in the docker group"
ctl 'id -nG' | tr ' ' '\n' | grep -qx kvm && echo "  note: the control user is in the kvm group (make demo-cluster-lab-agent may now run)" || echo "  note: the control user is not in the kvm group: no agent runs there (make demo-cluster-lab-agent is the staged leg)"
t0=$(now)
# An exclusive mkdir, with this run's ID written inside: the teardown removes the directory
# only when it finds that marker. ctl_dir_claim (scripts/lib-cluster.sh) records the intent
# first and gives it up only when the control host answers that nothing was made.
ctl_dir_claim "$SFILE" "$CTL_DIR" "$RUNID" || { no "could not create $CTL_DIR on the control host"; finish; }
ctl_put_release "$TGZ" "$CTL_REL" || { no "could not copy the release to the control host"; finish; }
measure "release tarball ($(stat -c %s "$TGZ") bytes) copied and unpacked over ssh in $(since "$t0") s"
COMPOSE_FLAG=""
if ctl 'docker compose version' >/dev/null 2>&1; then
  ok "the control host's Docker has Compose: $(ctl 'docker compose version' | head -1)"
else
  [ -x "$COMPOSE_BIN" ] || { no "the control host's Docker has no Compose plugin and DEMO_COMPOSE_BIN=$COMPOSE_BIN is not an executable"; finish; }
  ctl_note "scp $COMPOSE_BIN to $CTL_DIR/docker-compose; chmod 0755 $CTL_DIR/docker-compose"
  ctl_copy "$COMPOSE_BIN" "$CTL_DIR/docker-compose" && ctl "chmod 0755 $CTL_DIR/docker-compose" || { no "could not copy docker-compose to the control host"; finish; }
  COMPOSE_FLAG="--compose-bin $CTL_DIR/docker-compose"
  ok "the control host's Docker has no Compose plugin (installing one needs root): copied $COMPOSE_BIN ($("$COMPOSE_BIN" version | head -1)) for install-control.sh --compose-bin"
fi

step "3. install-control.sh --user (project $PROJECT, flamed on $ADDR:$FD_PORT, S3 on $ADDR:$S3_PORT)"
CTL_FLAGS="--prefix $CPREFIX --project $PROJECT --pg-port $PG_PORT --s3-bind $ADDR --s3-port $S3_PORT --listen $ADDR:$FD_PORT --metrics-listen 127.0.0.1:$MX_PORT $COMPOSE_FLAG"
did ctl_install
control_install "$CTL_REL" "$CTL_FLAGS" || finish
adv="$(ctl "sed -n 's/^FLAME_ADVERTISED_URL=//p' $CENV") $(ctl "sed -n 's/^FLAME_S3_ADVERTISED_ENDPOINT=//p' $CENV")"
[ "$adv" = "http://$ADDR:$FD_PORT http://$ADDR:$S3_PORT" ] && ok "control.env advertises $adv (flamed, then the S3 endpoint signed URLs carry)" || no "control.env advertises: $adv"
l_fd=$(ctl_listeners "$FD_PORT"); l_s3=$(ctl_listeners "$S3_PORT"); l_pg=$(ctl_listeners "$PG_PORT"); l_mx=$(ctl_listeners "$MX_PORT")
[ "$l_fd" = "$ADDR:$FD_PORT " ] && [ "$l_s3" = "$ADDR:$S3_PORT " ] && ok "flamed and S3 listen on $ADDR only ($l_fd$l_s3), not 0.0.0.0" || no "flamed listens on '$l_fd', S3 on '$l_s3'"
[ "$l_pg" = "127.0.0.1:$PG_PORT " ] && [ "$l_mx" = "127.0.0.1:$MX_PORT " ] && ok "Postgres and the metrics listen on loopback only ($l_pg$l_mx)" || no "Postgres listens on '$l_pg', metrics on '$l_mx'"
[ "$(ids_dev)" = "$DEV_BEFORE" ] && ok "this host's development containers are untouched so far" || no "the development containers changed"

export FLAME_URL=$URL FLAME_API_TOKEN=$API
if timeout 8 bash -c "</dev/tcp/$ADDR/$FD_PORT" 2>/dev/null; then
  if timeout 8 bash -c "</dev/tcp/$ADDR/$PG_PORT" 2>/dev/null; then no "Postgres' port $PG_PORT accepts a connection from this host"
  else ok "from this host $ADDR:$PG_PORT (Postgres) refuses a connection while $ADDR:$FD_PORT (flamed) accepts one"; fi
else no "this host cannot connect to $ADDR:$FD_PORT at all (firewall or tailnet ACL?)"; finish; fi

step "4. flame preflight --remote from this host, before any agent exists; then install-node.sh"
( cd / && nflame preflight --skip-vm --no-services --remote --url "$URL" --json ) > "$W/preflight-remote.json" 2>/dev/null
jq -r '.rows[] | select(.name | startswith("remote:")) | "  | \(.status) \(.name): \(.evidence)"' "$W/preflight-remote.json"
nrem=$(jq '[.rows[] | select((.name | startswith("remote:")) and .status=="PASS")] | length' "$W/preflight-remote.json" 2>/dev/null)
nag=$(nflame node ls --json 2>/dev/null | jq length)
[ "${nrem:-0}" = 4 ] && [ "$nag" = 0 ] && ok "the four remote rows PASS (address resolves, flamed answers, signed URLs name an address this host can dial, signed PUT and GET) with $nag nodes registered" \
  || no "remote rows passing: ${nrem:-0} of 4; nodes registered: $nag"
jq -e --arg h "$ADDR:$S3_PORT" '.rows[] | select(.name=="remote: object store address") | .evidence | contains($h)' "$W/preflight-remote.json" >/dev/null \
  && ok "preflight reports the address signed URLs name: $ADDR:$S3_PORT" || no "preflight's object store address row does not name $ADDR:$S3_PORT"
mkdir -p "$CACHE"
node_install() { # INDEX
  local i=$1 rc cg want_cg d=/run/systemd/system/${A_UNIT[$1]}.service.d
  # The unit as shipped, placed in the run's slice by a runtime drop-in written first.
  did "dropin_$i"; mkdir -p "$d" && printf '[Service]\nSlice=%s.slice\n' "$SLICE" > "$d/$CLUSTER_DROPIN" || { no "could not write $d/$CLUSTER_DROPIN"; return 1; }
  # The agent's cgroup root, where its unit will make it, recorded before the installer
  # enables the unit: the agent takes a lock file named for this path when it starts, and
  # a teardown after a shell that died right here must know which one.
  want_cg=/sys/fs/cgroup/$SLICE.slice/${A_UNIT[$i]}.service/agent-${A_NAME[$i]}
  state_put "$SFILE" "CG_$i" "$want_cg" || { no "could not record the cgroup root of ${A_UNIT[$i]}"; return 1; }
  did "node_$i"
  ( export FLAME_JOIN_TOKEN=$JOIN; "$REL/install-node.sh" --control-url "$URL" --name "${A_UNIT[$i]}" \
      --prefix "${A_PREFIX[$i]}" --etc "${A_ETC[$i]}" --cache "$CACHE" --node-name "${A_NAME[$i]}" \
      --set FLAME_VCPUS=2 --set FLAME_MEM_MIB=1024 ) > "$W/node-install-$i.log" 2>&1; rc=$?
  sed 's/^/  | /' "$W/node-install-$i.log"
  [ $rc = 0 ] && ok "install-node.sh exited 0 for ${A_UNIT[$i]} (${A_PREFIX[$i]}, ${A_ETC[$i]}, /etc/systemd/system/${A_UNIT[$i]}.service)" || { no "install-node.sh failed for ${A_UNIT[$i]} (exit $rc)"; return 1; }
  grep -qE 'downloaded, matches the pin|cached .* matches the pin' "$W/node-install-$i.log" \
    && ok "the Firecracker release and kernel came from $(grep -cE 'downloading' "$W/node-install-$i.log") downloads and the cache $CACHE, each checked against pins.env" || no "no pin check in the log"
  grep -q '^  VERDICT: PASS' "$W/node-install-$i.log" && grep -q 'PASS *remote: signed round trip' "$W/node-install-$i.log" && grep -q "PASS *remote: object store address *signed URLs name $ADDR:$S3_PORT" "$W/node-install-$i.log" \
    && ok "preflight --jailed --remote PASS from the installed layout, against $URL, before the unit was enabled" || no "the installer's preflight did not pass with its remote rows"
  [ "$(stat -c %a "${A_ETC[$i]}/agent.env")" = 600 ] && grep -qx "FLAME_URL=$URL" "${A_ETC[$i]}/agent.env" && ok "agent.env is mode 0600 and names $URL" || no "agent.env: mode $(stat -c %a "${A_ETC[$i]}/agent.env"), $(grep '^FLAME_URL=' "${A_ETC[$i]}/agent.env")"
  systemctl is-active -q "${A_UNIT[$i]}" && [ "$(systemctl is-enabled "${A_UNIT[$i]}" 2>/dev/null)" = enabled ] \
    && ok "${A_UNIT[$i]}.service active and enabled" || no "${A_UNIT[$i]}: $(systemctl is-active "${A_UNIT[$i]}") $(systemctl is-enabled "${A_UNIT[$i]}" 2>&1)"
  cg=$(agent_cg "${A_UNIT[$i]}")
  case "$cg" in "/sys/fs/cgroup/$SLICE.slice/${A_UNIT[$i]}.service") ok "${A_UNIT[$i]} runs in $SLICE.slice, where its connections have been recorded since before it started" ;;
    *) no "${A_UNIT[$i]} runs in '$cg', not in $SLICE.slice: its connections are not recorded" ;; esac
  [ "$cg/agent-${A_NAME[$i]}" = "$want_cg" ] && [ -d "$want_cg" ] && ok "its cgroup root is the one recorded before the unit was enabled ($want_cg)" \
    || no "the live cgroup root is '$cg/agent-${A_NAME[$i]}', not the recorded $want_cg (or it does not exist): the attempt-cgroup check and the lock sweep would look in the wrong place"
  node_active "${A_NAME[$i]}" "$VERSION"
  A_NODE[i]=$(node_field "${A_NAME[$i]}" node_id)
  node_row "${A_NAME[$i]}" "$VERSION" && [ -n "${A_NODE[$i]}" ] && ok "node ${A_NAME[$i]} (${A_NODE[$i]}) joined ACTIVE across the link, agent $VERSION" || no "node ${A_NAME[$i]} not ACTIVE with version $VERSION"
}
node_install 0 || finish
sample_listeners "after the first install" "${A_UNIT[0]}"
nflame node ls 2>&1 | sed 's/^/  /'

step "5. flame image push across the link; a job on a cold cache, then on a warm one"
IMG_DIR=${A_PREFIX[0]}/images/x86_64
IMG_BYTES=$(( $(stat -c %s "$IMG_DIR/vmlinux") + $(stat -c %s "$IMG_DIR/rootfs.ext4") ))
t0=$(now)
nflame image push demo:v1 "$IMG_DIR" > "$W/push.log" 2>&1; rc=$?
tp=$(since "$t0"); sed 's/^/  image /' "$W/push.log"
[ $rc = 0 ] && ok "image demo:v1 pushed (kernel and rootfs, $IMG_BYTES bytes)" || { no "image push failed"; finish; }
measure "image push: $IMG_BYTES bytes in $tp s = $(awk -v b="$IMG_BYTES" -v t="$tp" 'BEGIN{printf "%.1f", b/t/1048576}') MiB/s (signed PUTs from this host to $ADDR:$S3_PORT)"
declare -A EXPECT=()   # job -> "STATE sha256:payload"
EMPTY_SHA=$(tree_sha)
# The cache claims are made from the agent's cache directory and from the bytes that
# arrived from the store's port, not from the jobs having succeeded: a second transfer of
# the image would let both jobs succeed just the same.
ROOTFS_SHA=$(sed -n 's/.*"rootfs_sha256":"\([0-9a-f]*\)".*/\1/p' "$IMG_DIR/image.json")
KERNEL_SHA=$(sed -n 's/.*"kernel_sha256":"\([0-9a-f]*\)".*/\1/p' "$IMG_DIR/image.json")
ACACHE=${A_STATE[0]}/cache
cache_stat() { local f; for f in "$KERNEL_SHA" "$ROOTFS_SHA"; do [ -f "$ACACHE/$f" ] && stat -c '%n:%i:%Y:%s' "$ACACHE/$f"; done | tr '\n' ' '; }
c0=$(cache_stat); b0=$(nft_bytes s3_in)
t0=$(now)
JC=$(nflame job submit --wait --image demo:v1 -- true 2>&1 | sed -n 's/^job_id //p' | head -1); tc=$(since "$t0")
c1=$(cache_stat); b1=$(nft_bytes s3_in)
[ "$(job_state "$JC")" = SUCCEEDED ] && ok "job $JC (true) SUCCEEDED" || no "cold job: $(nflame job get "$JC" 2>&1 | head -1)"
EXPECT[$JC]="SUCCEEDED $EMPTY_SHA"
cj=$(cache_judge cold "$IMG_BYTES" "$((b1 - b0))" "$c0" "$c1")
[ "$(wc -w <<<"$c1")" = 2 ] && [ "$(sha256sum < "$ACACHE/$KERNEL_SHA" | cut -d' ' -f1)" = "$KERNEL_SHA" ] && [ "$(sha256sum < "$ACACHE/$ROOTFS_SHA" | cut -d' ' -f1)" = "$ROOTFS_SHA" ] \
  || cj="$cj the agent's cache does not hold the kernel and the rootfs under their digests ($(ls "$ACACHE" 2>/dev/null | tr '\n' ' '))"
[ -z "$cj" ] && ok "cold cache: neither image file was in ${A_UNIT[0]}'s cache before job $JC; both are there after it, each matching its digest; $((b1 - b0)) bytes arrived from $ADDR:$S3_PORT meanwhile (the image is $IMG_BYTES)" \
  || no "cold cache: $(tr '\n' ' ' <<<"$cj")"
measure "submit to result, trivial job, cold cache (the agent first fetches the $IMG_BYTES-byte image by signed GET): $tc s; the agent's own fetch is inside that time and is not timed apart"
t0=$(now)
JW=$(nflame job submit --wait --image demo:v1 -- true 2>&1 | sed -n 's/^job_id //p' | head -1); tw=$(since "$t0")
c2=$(cache_stat); b2=$(nft_bytes s3_in)
[ "$(job_state "$JW")" = SUCCEEDED ] && ok "job $JW (true) SUCCEEDED" || no "warm job: $(nflame job get "$JW" 2>&1 | head -1)"
EXPECT[$JW]="SUCCEEDED $EMPTY_SHA"
cj=$(cache_judge warm "$IMG_BYTES" "$((b2 - b1))" "$c1" "$c2")
[ -z "$cj" ] && ok "warm cache: job $JW ran from the same two cached files (same inode, time and size) and only $((b2 - b1)) bytes arrived from $ADDR:$S3_PORT: the image did not cross the link again" \
  || no "warm cache: $(tr '\n' ' ' <<<"$cj")"
neg=$(cache_judge warm "$IMG_BYTES" "$IMG_BYTES" "$c1" "$c2")
[ -n "$neg" ] && neg_ok "the same judgment fails when an image's worth of bytes arrives during the second job" || neg_bad "the warm-cache judgment accepts a second transfer of the image"
measure "submit to result, trivial job, warm cache: $tw s"
# A signed GET of the rootfs from this host by curl, in the CLI's cgroup. This is the
# link's rate for one stream, measured by the harness; it is not the agent's fetch above.
api() { in_cli curl -fsS -H "Authorization: Bearer $FLAME_API_TOKEN" "$@"; }
GET_URL=$(api -H 'Content-Type: application/json' -d "{\"digests\":[\"sha256:$ROOTFS_SHA\"]}" "$URL/v1/blobs/uploads" | jq -r '.uploads[0].get.url // empty')
if [ -n "$GET_URL" ]; then
  read -r gb gt gs <<<"$(in_cli curl -fsS -o "$W/rootfs.get" -w '%{size_download} %{time_total} %{speed_download}' "$GET_URL")"
  [ "$(sha256sum "$W/rootfs.get" | cut -d' ' -f1)" = "$ROOTFS_SHA" ] && ok "a signed GET of the rootfs from this host returns the pushed bytes (sha256:${ROOTFS_SHA:0:12})" || no "the signed GET returned other bytes"
  measure "signed GET from this host (curl in the CLI's cgroup, one stream; not the agent's own fetch): $gb bytes in $gt s = $(awk -v s="$gs" 'BEGIN{printf "%.1f", s/1048576}') MiB/s"
  rm -f "$W/rootfs.get"
else no "flamed gave no signed GET for the pushed rootfs"; fi
# Round trips: a new connection, then requests on the same connection (what a heartbeat is).
rt=(); for _ in $(seq 1 11); do rt+=(-o /dev/null "$URL/v1/healthz"); done
in_cli curl -s -w '%{time_connect} %{time_total}\n' "${rt[@]}" > "$W/rt.txt" 2>/dev/null
measure "HTTP round trip to flamed: first request (new connection) $(awk 'NR==1{printf "%.0f ms, of which connect %.0f ms", $2*1000, $1*1000}' "$W/rt.txt"); on the kept-alive connection, as a heartbeat is sent: median $(awk 'NR>1{print $2*1000}' "$W/rt.txt" | sort -n | sed -n '5p' | xargs printf '%.0f') ms, max $(awk 'NR>1{print $2*1000}' "$W/rt.txt" | sort -n | tail -1 | xargs printf '%.0f') ms (10 requests)"
measure "ICMP round trip to $ADDR: $(ping -c 5 -q "$ADDR" 2>/dev/null | sed -n 's/^rtt.*= \([0-9.]*\)\/\([0-9.]*\)\/\([0-9.]*\).*/min \1 avg \2 max \3 ms/p')"

step "6. a job with an input file, its console followed live from this host, the result fetched and extracted"
head -c 262144 /dev/urandom > "$W/input.bin"
SCRIPT='ts(){ adjtimex | awk "/tv_sec/{s=\$2}/tv_usec/{u=\$2}END{printf \"%d.%06d\", s, u}"; }
i=1; while [ $i -le 15 ]; do echo "tick $i $(ts)"; i=$((i+1)); sleep 1; done; cp in/data out/copy; echo finished > out/marker'
J1=$(submit --image demo:v1 --input "data=$W/input.bin" -- sh -c "$SCRIPT")
echo "  job $J1: 262144 input bytes; prints 15 lines, one a second"
( nflame job logs -f "$J1" | tee "$W/follow.raw" | while IFS= read -r l; do
    case "$l" in tick*) echo "$(date +%s.%N) $l";; esac; done > "$W/follow.timed" ) &
FPID=$!
nwait "$J1" 240
wait $FPID
mkdir -p "$W/exp1" && cp "$W/input.bin" "$W/exp1/copy" && echo finished > "$W/exp1/marker"
EXPECT[$J1]="SUCCEEDED $("$NFLAME" debug pack-sha "$W/exp1" | cut -d' ' -f1)"
nflame job result "$J1" --extract "$W/out1" >/dev/null 2>&1
[ "$(job_state "$J1")" = SUCCEEDED ] && cmp -s "$W/out1/copy" "$W/input.bin" && [ "$(cat "$W/out1/marker" 2>/dev/null)" = finished ] \
  && ok "job $J1 SUCCEEDED; the extracted output holds the input's 262144 bytes back and the marker" || no "job $J1: $(nflame job get "$J1" 2>&1 | head -1); extracted: $(ls "$W/out1" 2>/dev/null | tr '\n' ' ')"
n=$(grep -c ' tick ' "$W/follow.timed")
first=$(head -1 "$W/follow.timed" | awk '{print $1}'); last=$(tail -1 "$W/follow.timed" | awk '{print $1}')
awk '{ printf "%.3f\n", $1 - $4 }' "$W/follow.timed" | sort -n > "$W/delays"
[ "$n" = 15 ] && ok "the follower showed all 15 lines" || no "the follower showed $n of 15 lines"
if [ -n "$first" ] && awk -v a="$first" -v b="$last" 'BEGIN{exit !(b-a > 7)}'; then ok "the lines arrived over $(awk -v a="$first" -v b="$last" 'BEGIN{printf "%.1f", b-a}') s: live, not all at the end"
else no "the lines were not shown live (first $first, last $last)"; fi
nflame job logs "$J1" > "$W/final.raw" 2>/dev/null
cmp -s "$W/follow.raw" "$W/final.raw" && [ -s "$W/final.raw" ] && ok "flame job logs after the end gives the bytes the follower showed ($(wc -c < "$W/final.raw"))" || no "flame job logs differs from what was followed"
[ -s "$W/delays" ] && measure "console line printed in the guest to shown by flame job logs -f on this host: min $(head -1 "$W/delays") median $(sed -n "$(( (n+1)/2 ))p" "$W/delays") max $(tail -1 "$W/delays") s (segments are sealed every 2 s; the follower polls every 0.5 s)"

step "7. a second agent joins the running cluster (its own prefix, unit and state directory)"
node_install 1 || finish
nflame node ls 2>&1 | sed 's/^/  /'
[ "$(nflame node ls --json | jq '[.[] | select(.state=="ACTIVE")] | length')" = 2 ] && ok "two nodes ACTIVE" || no "not two ACTIVE nodes"
sample_listeners "after the second install" "${A_UNIT[@]}"

step "8. drain: the node running a job is drained, finishes it and leaves"
J2=$(submit --image demo:v1 -- sh -c 'sleep 12; echo drained > out/who'); EXPECT[$J2]="SUCCEEDED $(tree_sha who drained)"
ND=$(running_on "$J2") && di=$(idx_of_node "$ND") || { no "job $J2 never ran on one of the two nodes"; di=0; ND=${A_NODE[0]}; }
DU=${A_UNIT[$di]}
nflame node drain "$ND" 2>&1 | sed 's/^/  drain: /'
t0=$(now)
J2B=$(submit --image demo:v1 -- sh -c 'echo other > out/who'); EXPECT[$J2B]="SUCCEEDED $(tree_sha who other)"
nwait "$J2" 120; nwait "$J2B" 120
[ "$(job_state "$J2")" = SUCCEEDED ] && [ "$(attempt_states "$J2")" = SUCCEEDED ] && ok "job $J2, running on the drained node ${A_NAME[$di]}, finished there on its one attempt" || no "job $J2: $(job_state "$J2"), attempts $(attempts_of "$J2")"
nb=$(nflame job get "$J2B" --json | jq -r '.attempts[0].node_id')
[ "$(job_state "$J2B")" = SUCCEEDED ] && [ "$nb" != "$ND" ] && ok "job $J2B, submitted after the drain, ran on the other node" || no "job $J2B: $(job_state "$J2B") on node $nb (drained node $ND)"
for _ in $(seq 1 150); do [ "$(node_field "${A_NAME[$di]}" state)" = LEFT ] && ! systemctl is-active -q "$DU" && break; sleep 0.5; done
[ "$(node_field "${A_NAME[$di]}" state)" = LEFT ] && ok "node ${A_NAME[$di]} is LEFT $(since "$t0") s after the drain" || no "drained node state: $(node_field "${A_NAME[$di]}" state)"
dst="$(systemctl show -p ActiveState --value "$DU") $(systemctl show -p Result --value "$DU") $(systemctl show -p ExecMainStatus --value "$DU")"
[ "$dst" = "inactive success 0" ] && ok "$DU.service exited 0 by itself and was not restarted (inactive, Result=success)" || no "$DU after the drain: $dst"
systemctl start "$DU"
node_active "${A_NAME[$di]}" "$VERSION" && ok "started again, the node is ACTIVE under the same node ID ($(node_field "${A_NAME[$di]}" node_id))" || no "the drained node did not rejoin: $(node_field "${A_NAME[$di]}" state)"
[ "$(node_field "${A_NAME[$di]}" node_id)" = "$ND" ] || no "the node rejoined under another ID"
sample_listeners "after the drain" "${A_UNIT[@]}"

step "9. an agent is killed with SIGKILL mid-job; the job is run again and finishes"
J3=$(submit --image demo:v1 -- sh -c 'sleep 25; echo survived > out/who'); EXPECT[$J3]="SUCCEEDED $(tree_sha who survived)"
NK=$(running_on "$J3") && ki=$(idx_of_node "$NK") || { no "job $J3 never ran"; ki=0; }
KU=${A_UNIT[$ki]}
KP=$(systemctl show -p MainPID --value "$KU"); nr0=$(systemctl show -p NRestarts --value "$KU"); reg0=$(agent_log "$KU" | grep -c '"registered"')
if [ "${KP:-0}" != 0 ] && [ "$(readlink "/proc/$KP/exe")" = "${A_PREFIX[$ki]}/bin/flame-agent" ]; then
  kill -KILL "$KP"; t0=$(now); echo "  SIGKILL $KU (pid $KP, exe ${A_PREFIX[$ki]}/bin/flame-agent) while job $J3 runs on ${A_NAME[$ki]}"
else no "$KU's main PID $KP is not ${A_PREFIX[$ki]}/bin/flame-agent; not killing"; fi
for _ in $(seq 1 60); do [ "$(systemctl show -p NRestarts --value "$KU")" -gt "$nr0" ] && systemctl is-active -q "$KU" && break; sleep 0.5; done
KP2=$(systemctl show -p MainPID --value "$KU")
[ "$(systemctl show -p NRestarts --value "$KU")" = $((nr0 + 1)) ] && [ "$KP2" != "$KP" ] && ok "systemd restarted $KU: NRestarts $nr0 -> $((nr0 + 1)), pid $KP -> $KP2" || no "$KU after the kill: NRestarts $(systemctl show -p NRestarts --value "$KU"), pid $KP2"
nwait "$J3" 240
a3=$(attempts_of "$J3")
[ "$(job_state "$J3")" = SUCCEEDED ] && [ "$(grep -o SUCCEEDED <<<"$a3" | wc -l)" = 1 ] && [ "$(wc -w <<<"$a3")" -ge 2 ] && grep -q LOST <<<"$a3" \
  && ok "job $J3 SUCCEEDED $(since "$t0") s after the kill; attempts: $a3" || no "job $J3: $(job_state "$J3"); attempts: $a3"
[ "$(agent_log "$KU" | grep -c '"registered"')" -gt "$reg0" ] && node_active "${A_NAME[$ki]}" "$VERSION" && ok "the restarted agent registered a new session and its node is ACTIVE" || no "the killed agent did not rejoin"
[ "$(agent_cg "$KU")" = "/sys/fs/cgroup/$SLICE.slice/$KU.service" ] || no "the restarted $KU is not in $SLICE.slice"
sample_listeners "after the agent kill" "${A_UNIT[@]}"

step "10. flamed is killed mid-job; its unit restarts it; the agents ride through"
J4=$(submit --image demo:v1 -- sh -c 'sleep 20; echo rode > out/who'); EXPECT[$J4]="SUCCEEDED $(tree_sha who rode)"
running_on "$J4" >/dev/null || no "job $J4 never ran"
flamed_unit() { ctl "systemctl --user show -p $1 --value flamed.service"; }
fp0=$(flamed_unit MainPID); fn0=$(flamed_unit NRestarts)
r0=$(agent_log "${A_UNIT[0]}" | grep -c '"registered"'); r1=$(agent_log "${A_UNIT[1]}" | grep -c '"registered"')
sf0=$(cat <(agent_log "${A_UNIT[0]}") <(agent_log "${A_UNIT[1]}") | grep -c 'self-fencing')
ctl_note "systemctl --user kill --kill-whom=main -s KILL flamed.service"
ctl 'systemctl --user kill --kill-whom=main -s KILL flamed.service'; t0=$(now)
echo "  SIGKILL flamed (pid $fp0) through its unit while job $J4 runs"
sleep 0.3
down=""; for _ in $(seq 1 240); do
  if in_cli curl -fsS -m 2 -o /dev/null "$URL/v1/healthz" 2>/dev/null; then [ -n "$down" ] && break; else down=1; fi
  sleep 0.25
done
out=$(since "$t0")
fp1=$(flamed_unit MainPID); fn1=$(flamed_unit NRestarts)
[ "${fn1:-0}" = $((fn0 + 1)) ] && [ "$fp1" != "$fp0" ] && [ -n "$down" ] && ok "flamed restarted by its unit: NRestarts $fn0 -> $fn1, pid $fp0 -> $fp1; /v1/healthz answered again $out s after the kill" \
  || no "flamed restart: NRestarts $fn0 -> ${fn1:-?}, pid $fp0 -> ${fp1:-?}, outage seen: ${down:-no}"
measure "flamed outage seen from this host after SIGKILL (unit restart, store wait, migrate, serve): $out s"
nwait "$J4" 240
[ "$(job_state "$J4")" = SUCCEEDED ] && [ "$(attempt_states "$J4")" = SUCCEEDED ] && ok "job $J4 SUCCEEDED on its first and only attempt: the running VM was not disturbed" || no "job $J4: $(job_state "$J4"); attempts: $(attempts_of "$J4")"
[ "$(agent_log "${A_UNIT[0]}" | grep -c '"registered"')" = "$r0" ] && [ "$(agent_log "${A_UNIT[1]}" | grep -c '"registered"')" = "$r1" ] \
  && [ "$(cat <(agent_log "${A_UNIT[0]}") <(agent_log "${A_UNIT[1]}") | grep -c 'self-fencing')" = "$sf0" ] \
  && ok "neither agent registered again or fenced itself: both kept their sessions through the restart" || no "an agent re-registered or self-fenced during flamed's restart"
sample_listeners "after flamed's restart" "${A_UNIT[@]}"

step "11. the link is cut for $CUT s (session TTL 10 s) by a rule on this host; fence, self-fence, re-register, one result"
J5=$(submit --image demo:v1 -- sh -c 'sleep 25; echo reconnected > out/who'); EXPECT[$J5]="SUCCEEDED $(tree_sha who reconnected)"
NC=$(running_on "$J5") && ci=$(idx_of_node "$NC") || { no "job $J5 never ran"; ci=0; }
CU=${A_UNIT[$ci]}
VP=""; for _ in $(seq 1 100); do VP=$(vmm_uids "$(agent_cg "$CU")" | head -1 | cut -d: -f1); [ -n "$VP" ] && break; sleep 0.1; done
s0=$(node_field "${A_NAME[0]}" session_id); s1=$(node_field "${A_NAME[1]}" session_id)
r0=$(agent_log "${A_UNIT[0]}" | grep -c '"registered"'); r1=$(agent_log "${A_UNIT[1]}" | grep -c '"registered"')
# Who the two agents are before the cut: main PID, that process's start time, NRestarts.
id0=$(unit_ident "${A_UNIT[0]}"); id1=$(unit_ident "${A_UNIT[1]}"); tcut=$(date +%s)
[ -n "$VP" ] && echo "  job $J5 runs on ${A_NAME[$ci]}; its VMM is pid $VP ($(cat "/proc/$VP/comm" 2>/dev/null), uid $(awk '/^Uid:/ {print $2}' "/proc/$VP/status" 2>/dev/null))" || no "no VMM found under $CU before the cut"
cut_on && t0=$(now) && echo "  link cut: this host drops its packets to $ADDR ports $FD_PORT and $S3_PORT (ssh stays, to look at the other side)"
in_cli curl -fsS -m 3 -o /dev/null "$URL/v1/healthz" 2>/dev/null && no "flamed still answers this host during the cut" || ok "flamed is unreachable from this host"
vgone=""; while awk -v a="$t0" -v b="$(now)" -v c="$CUT" 'BEGIN{exit !(b-a < c)}'; do
  if [ -z "$vgone" ] && [ -n "$VP" ] && [ ! -d "/proc/$VP" ]; then vgone=$(since "$t0"); fi
  sleep 0.25
done
lost=$(lab_flame node ls --json | jq -r '[.[] | select(.state=="LOST") | .name] | sort | join(" ")')
a5cut=$(lab_flame job get "$J5" --json | jq -r '[.attempts[]? | .state + (if .reason then "(" + .reason + ")" else "" end)] | join(" ")')
dr=$(nft_counter cut_drops)
[ -n "$vgone" ] && ok "self-fence: the VMM (pid $VP) was gone $vgone s into the cut, killed by its agent with the control plane unreachable" || no "the VMM (pid ${VP:-?}) was still alive after $CUT s without the control plane"
fence_lines=$(agent_log_since "$CU" "$tcut" | grep -c 'self-fencing: no heartbeat accepted')
[ "$fence_lines" -ge 1 ] && ok "the agent logged, during this cut: $(agent_log_since "$CU" "$tcut" | grep -m1 -o '"msg":"self-fencing[^}]*' | tr -d '"')" || no "no self-fencing line in $CU's journal since the cut began"
[ "$lost" = "$(printf '%s\n' "${A_NAME[@]}" | sort | tr '\n' ' ' | sed 's/ $//')" ] && ok "fence: seen on the control host during the cut, both nodes are LOST ($lost); job $J5's attempt there: $a5cut" || no "nodes LOST during the cut: '$lost'; attempt: $a5cut"
grep -q LOST <<<"$a5cut" || no "the cut attempt was not LOST on the control host during the cut: $a5cut"
cut_off && t1=$(now) && echo "  link restored after $(since "$t0") s ($dr packets dropped)"
node_active "${A_NAME[0]}" "$VERSION"; act0=$?; node_active "${A_NAME[1]}" "$VERSION"; act1=$?; back=$(since "$t1")
n0=$(node_field "${A_NAME[0]}" session_id); n1=$(node_field "${A_NAME[1]}" session_id)
id0b=$(unit_ident "${A_UNIT[0]}"); id1b=$(unit_ident "${A_UNIT[1]}")
cj=$(cut_judge "$id0" "$id0b" "$id1" "$id1b" "$act0" "$act1" "$s0" "$n0" "$s1" "$n1" "$fence_lines")
[ "$(agent_log "${A_UNIT[0]}" | grep -c '"registered"')" -gt "$r0" ] && [ "$(agent_log "${A_UNIT[1]}" | grep -c '"registered"')" -gt "$r1" ] || cj="$cj an agent logged no new registration"
[ -z "$cj" ] && ok "re-register: both nodes ACTIVE $back s after the link came back, with new sessions ($s0 -> $n0, $s1 -> $n1), as the processes they were before the cut (pid:start:restarts $id0 and $id1, unchanged: no unit restarted)" \
  || no "re-register: $(tr '\n' ' ' <<<"$cj")"
neg=$(cut_judge "$id0" "${id0b%:*}:$(( ${id0b##*:} + 1 ))" "$id1" "$id1b" "$act0" "$act1" "$s0" "$n0" "$s1" "$n1" "$fence_lines")
[ -n "$neg" ] && neg_ok "the same judgment, given one more restart of ${A_UNIT[0]}, fails: $(head -1 <<<"$neg")" || neg_bad "the re-register judgment accepts a restarted agent"
measure "link restored to both nodes ACTIVE again: $back s"
nwait "$J5" 240
a5=$(attempts_of "$J5")
[ "$(job_state "$J5")" = SUCCEEDED ] && [ "$(grep -o SUCCEEDED <<<"$a5" | wc -l)" = 1 ] && grep -q LOST <<<"$a5" \
  && ok "job $J5 was run again and SUCCEEDED $(since "$t1") s after the link came back; attempts: $a5" || no "job $J5: $(job_state "$J5"); attempts: $a5"
nflame job result "$J5" --extract "$W/out5" >/dev/null 2>&1; [ "$(cat "$W/out5/who" 2>/dev/null)" = reconnected ] && ok "its one result extracts to who=reconnected" || no "job $J5's result does not extract"
sample_listeners "after the cut" "${A_UNIT[@]}"

step "12. the oracle"
NJOBS=${#EXPECT[@]}
for j in "${!EXPECT[@]}"; do echo "$j ${EXPECT[$j]}"; done > "$W/expect.txt"
ctl_note "scp expect.txt to $CTL_DIR/expect.txt (the audit's expected states and digests)"
ctl_copy "$W/expect.txt" "$CTL_DIR/expect.txt"
if ctl "set -a; . $CENV; set +a; $CBIN/flame debug audit --blobs --expect $CTL_DIR/expect.txt" > "$W/audit.log" 2>&1; then
  ok "the control host's flame debug audit --blobs passes against its own Postgres and bucket: $(tail -1 "$W/audit.log")"
else no "audit on the control host failed"; tail -8 "$W/audit.log" | sed 's/^/  | /'; fi
nj=$(lab_sql "select count(*), count(*) filter (where state in ('SUCCEEDED','FAILED','CANCELLED')) from jobs" | tr '|' ' ')
[ "$nj" = "$NJOBS $NJOBS" ] && ok "$NJOBS jobs submitted, $NJOBS rows, all terminal (the control host's Postgres)" || no "jobs submitted $NJOBS; rows and terminal rows: $nj"
nres=$(ctl "set -a; . $CENV; set +a; $CBIN/flame debug bucket-ls jobs/" 2>/dev/null | awk '$2 ~ /\/result\.json$/' | wc -l)
[ "$nres" = "$NJOBS" ] && ok "$nres result.json objects in the bucket for $NJOBS jobs: one each" || no "$nres result.json objects for $NJOBS jobs"
sed "1s/sha256:[0-9a-f]\{8\}/sha256:00000000/" "$W/expect.txt" > "$W/expect-bad.txt"
ctl_note "scp expect-bad.txt to $CTL_DIR/expect-bad.txt (the same with one digest changed, for the negative leg)"
ctl_copy "$W/expect-bad.txt" "$CTL_DIR/expect-bad.txt"
expect_fail "the audit with one expected digest changed fails" 'AUDIT: FAIL \([0-9]+ problems\)' ctl "set -a; . $CENV; set +a; $CBIN/flame debug audit --expect $CTL_DIR/expect-bad.txt"
# Signed URLs, as text: every route the CLI uses that hands one out.
{ api -H 'Content-Type: application/json' -d "{\"digests\":[\"sha256:$ROOTFS_SHA\",\"sha256:$(head -c 32 /dev/urandom | sha256sum | cut -d' ' -f1)\"]}" "$URL/v1/blobs/uploads"
  api "$URL/v1/jobs/$J1/result"; api "$URL/v1/jobs/$J5/result"
} 2>/dev/null | jq -r '.. | objects | select(has("url") and has("method")) | .url' > "$W/signed-urls.txt"
nsu=$(wc -l < "$W/signed-urls.txt"); badsu=$(sed -E 's#^(https?://[^/]+)/.*#\1#' "$W/signed-urls.txt" | grep -vcx "http://$ADDR:$S3_PORT")
[ "$nsu" -ge 6 ] && [ "$badsu" = 0 ] && ok "all $nsu signed URLs flamed handed out (a blob PUT, a blob GET, two results' outputs, outcomes and log segments) name http://$ADDR:$S3_PORT" \
  || no "$badsu of $nsu signed URLs name another address: $(sed -E 's#^(https?://[^/]+)/.*#\1#' "$W/signed-urls.txt" | sort | uniq -c | tr '\n' ' ')"
# What was really dialed, as far as it was observed. Observed: every new connection of a
# process in $SLICE.slice (both agent units, from before either started, through every
# restart) and of a process in the CLI's cgroup (every CLI and curl call of this harness;
# a call that could not join the cgroup was not made and is counted below). Not observed
# by cgroup: install-node.sh's own preflight and downloads, and this harness's ssh.
echo "  dialed from $SLICE.slice (the agents): $(nft_set agent_dials); from the CLI's cgroup: $(nft_set cli_dials)"
echo "  dialed at $ADDR by anything on this host, by port: $(nft_set ctl_ports)(22 is this harness's ssh)"
b=$(dials_bad agent_dials); ao=$(nft_counter agent_other)
[ -z "$b" ] && [ "$ao" = 0 ] && ok "every new connection from $SLICE.slice, recorded from before the first agent started and through each restart, went to $ADDR:$FD_PORT or $ADDR:$S3_PORT (no other address or port, no UDP, no IPv6)" || no "agents dialed: '$b', other-protocol connections $ao"
b=$(dials_bad cli_dials); co=$(nft_counter cli_other)
[ -z "$b" ] && [ "$co" = 0 ] && ok "every new connection from the CLI's cgroup went to $ADDR:$FD_PORT or $ADDR:$S3_PORT" || no "the CLI dialed: '$b', other-protocol connections $co"
[ ! -s "$W/cg-join-failed" ] && ok "every CLI and curl call of the harness ran inside the CLI's cgroup: none failed to join it" || no "calls that could not join the CLI's cgroup (and were not made): $(wc -l < "$W/cg-join-failed")"
st=$(nft_counter stray)
[ "$st" = 0 ] && ok "no process on this host, in a watched cgroup or not, opened a TCP connection to port $FD_PORT or $S3_PORT on any other address (a loopback or Compose-name URL would)" || no "$st connections to port $FD_PORT or $S3_PORT on another address"
pgc=$(nft list set inet "$NFT" ctl_ports | tr ',' '\n' | sed -n "s/.*[{ ]$PG_PORT counter packets \([0-9]*\).*/\1/p")
[ "${pgc:-0}" -le 1 ] && ok "nothing on this host dialed Postgres at $ADDR:$PG_PORT beyond this harness's one refused probe (SYNs seen: ${pgc:-0})" || no "$pgc connection attempts from this host to Postgres' port $PG_PORT"
fc=$(nft_set from_ctl); fco=$(nft_counter from_ctl_other)
[ -z "$fc" ] && [ "$fco" = 0 ] && ok "no new IPv4 flow from $ADDR reached this host while the table was up: no TCP connection, nothing of another protocol (nothing dials a node; IPv6 and other source addresses are not watched)" || no "from $ADDR to this host: TCP connections by port '$fc', new flows of other protocols $fco"
sample_listeners "at the oracle" "${A_UNIT[@]}"
[ "$LSAMPLES" -ge 6 ] && [ -z "$LFOUND" ] && ok "the agents' processes held no listening TCP or bound UDP socket at any of the $LSAMPLES instants sampled (after each install and each leg)" || no "agent listening sockets: $LFOUND ($LSAMPLES samples)"
# Leftovers of attempts, with both agents still running. Attempt cgroups are looked for
# where the agent makes them: <unit cgroup>/agent-<node name>/attempt-<id>.
vl=""; al=""; cl=""; cgs=0
for i in 0 1; do
  ucg=$(agent_cg "${A_UNIT[$i]}")
  [ -n "$ucg" ] && [ -d "$ucg/agent-${A_NAME[$i]}" ] && cgs=$((cgs + 1))
  vl="$vl$(vmm_uids "${ucg:-/nonexistent}")"
  al="$al$(ls "${A_STATE[$i]}/attempts" 2>/dev/null | tr '\n' ' ')"
  cl="$cl$(attempt_cgroups "${ucg:-/nonexistent}" | tr '\n' ' ')"
done
hv=$(vmm_under /var/lib/flamethrower | tr '\n' ' ')
[ -d "${A_STATE[0]}/attempts" ] || [ -d "${A_STATE[0]}" ] || no "no state directory ${A_STATE[0]}: the leftover check would prove nothing"
[ "$cgs" = 2 ] || no "found $cgs of 2 agent cgroup roots: the attempt-cgroup check would prove nothing"
[ -z "$vl$al$cl$hv" ] && ok "no VMM, attempt directory or attempt cgroup left under either agent after $NJOBS jobs, a kill and a self-fence" || no "left: VMMs '$vl$hv' attempt dirs '$al' cgroups '$cl'"
# An attempt cgroup with no process in it is what a leak looks like: no VMM scan sees it.
canary_cg=$(agent_cg "${A_UNIT[0]}")/agent-${A_NAME[0]}/attempt-canary-$$
if mkdir "$canary_cg" 2>/dev/null; then
  seen=$(attempt_cgroups "$(agent_cg "${A_UNIT[0]}")")
  rmdir "$canary_cg"
  [ "$seen" = "$canary_cg" ] && [ ! -e "$canary_cg" ] && neg_ok "an empty attempt cgroup planted under ${A_UNIT[0]}'s cgroup root is found by the same check (and removed again)" || neg_bad "the attempt-cgroup check did not see a planted empty cgroup (saw '$seen')"
else neg_bad "could not plant an empty attempt cgroup at $canary_cg"; fi
# Negative legs for the checks above.
vmm_canary "$W"
python3 -c 'import socket,time,sys; s=socket.socket(); s.bind(("127.0.0.1",0)); s.listen(1); print(s.getsockname()[1], flush=True); time.sleep(30)' > "$W/listener.port" &
LPID=$!; for _ in $(seq 1 30); do [ -s "$W/listener.port" ] && break; sleep 0.1; done
[ -n "$(listeners_of "$LPID")" ] && neg_ok "a listening socket planted in a scratch process (pid $LPID) is seen by the same check" || neg_bad "the listening-socket check missed a planted listener"
kill "$LPID" 2>/dev/null; wait "$LPID" 2>/dev/null
in_cli timeout 3 bash -c "</dev/tcp/127.0.0.1/$S3_PORT" 2>/dev/null
[ -n "$(dials_bad cli_dials)" ] && [ "$(nft_counter stray)" -gt 0 ] && neg_ok "a dial to 127.0.0.1:$S3_PORT planted in the CLI's cgroup fails the dial checks ($(dials_bad cli_dials); stray $(nft_counter stray))" || neg_bad "a planted loopback dial went unseen"
MYADDR=$(ip -4 route get "$ADDR" 2>/dev/null | sed -n 's/.* src \([0-9.]*\).*/\1/p')
ctl_note "(a probe, not a change: one TCP connection attempt from the control host to $MYADDR:9, for the negative leg) timeout 5 bash -c '</dev/tcp/$MYADDR/9'"
ctl "timeout 5 bash -c '</dev/tcp/$MYADDR/9' 2>/dev/null; true"
[ -n "$(nft_set from_ctl)" ] && neg_ok "a connection opened from the control host to this host ($MYADDR:9) is counted ($(nft_set from_ctl))" || neg_bad "a connection from the control host went unseen"

step "13. uninstall both sides; what is left on either host"
# The same teardown the recovery command runs (cluster_teardown, scripts/lib-cluster.sh):
# each uninstaller's exit status is checked and each host inspected before anything a
# retry would need is deleted.
# The leftover check's negative leg, before the teardown and away from anything real: a
# throwaway prefix under the run's scratch directory, made by an exclusive mkdir. Only a
# directory that mkdir made is planted in and removed.
CANARY_DIR=$W/leftover-canary; CANARY_UNIT=flame-canary-$$
if [ -z "$(node_left "$CANARY_UNIT" "$CANARY_DIR/prefix" "$CANARY_DIR/etc" "$CANARY_DIR/state" "$SLICE")" ] && mkdir "$CANARY_DIR" && mkdir "$CANARY_DIR/prefix"; then
  echo canary > "$CANARY_DIR/prefix/canary"
  [ "$(node_left "$CANARY_UNIT" "$CANARY_DIR/prefix" "$CANARY_DIR/etc" "$CANARY_DIR/state" "$SLICE")" = "$CANARY_DIR/prefix" ] && neg_ok "a file planted in a throwaway prefix ($CANARY_DIR/prefix, under the run's scratch) is found by the leftover check the teardown uses" || neg_bad "the leftover check missed a planted file"
  rm -f -- "$CANARY_DIR/prefix/canary"; rmdir -- "$CANARY_DIR/prefix" "$CANARY_DIR"
  [ -e "$CANARY_DIR" ] && no "the throwaway prefix $CANARY_DIR could not be removed"
else neg_bad "could not make the throwaway prefix $CANARY_DIR for the leftover check's negative leg"; fi
cluster_teardown "$SFILE" nodes; td=$?
stl=$(lab_flame node ls --json | jq -r '[.[] | .state] | sort | join(" ")')
[ "$stl" = "LEFT LEFT" ] && ok "uninstalling the nodes drained and deregistered both first (LEFT LEFT)" || no "node states after the uninstall: $stl"
if [ $td = 0 ]; then cluster_teardown "$SFILE" control; td=$?; fi
if [ $td = 0 ]; then
  TORN_DOWN=1
  ok "teardown verified on both hosts; the run's state file is gone. Kept on purpose: the download cache $CACHE on this host, and the pulled images on the control host (listed below)"
  # Nothing is created on this host after this point: the state that could undo it is gone.
else
  FAIL=1; TORN_DOWN=1   # said once, above, with the recovery command; the EXIT trap does not repeat it
fi
if nft_tables_like flame_cluster; then
  [ -z "$NFT_LIKE" ] && ok "nft list tables ran on this host and shows no flame_cluster table" || no "an nftables table of a cluster demo is on this host: $NFT_LIKE"
else no "nft could not list the tables on this host ($NFT_ERR): whether a flame_cluster table is left is not known"; fi
if [ $td = 0 ]; then
  [ ! -e "$CLUSTER_STATE_ROOT" ] && [ ! -L "$CLUSTER_STATE_ROOT" ] && ok "no state of any cluster run is left on this host: $CLUSTER_STATE_ROOT does not exist" \
    || no "state left on this host under $CLUSTER_STATE_ROOT: $(ls -A "$CLUSTER_STATE_ROOT" 2>&1 | tr '\n' ' ')"
fi
SNAP_AFTER=$(lab_snapshot)
[ -z "$EVID" ] || printf '%s\n' "$SNAP_AFTER" > "$EVID/ctl-after.txt"
if d=$(diff <(printf '%s\n' "$SNAP_BEFORE") <(printf '%s\n' "$SNAP_AFTER")); then
  ok "the control host's listening sockets, containers, volumes, networks, running user services, k3s unit and running pods are what they were before the run ($(grep -c . <<<"$SNAP_AFTER") lines compared)"
else no "the control host changed:"; sed 's/^/  | /' <<<"$d"; fi
IMAGES_AFTER=$(ctl "docker images --format '{{.Repository}}:{{.Tag}}' | sort" | tr '\n' ' ')
echo "  images on the control host: before: $IMAGES_BEFORE; after: $IMAGES_AFTER(pulled images are kept)"
[ "$(ids_dev)" = "$DEV_BEFORE" ] && ok "this host's development containers have the same IDs and start times as before" || no "the development containers changed"
[ "$(fc_digests)" = "$FC_BEFORE" ] && ok "/opt/lab-firecracker and /usr/local/bin/firecracker unchanged (digests)" || no "lab-firecracker or /usr/local/bin/firecracker changed"
[ "$(ls /etc/systemd/system /run/systemd/system | sort | md5sum)" = "$UNITS_BEFORE" ] && [ "$(ls -A /var/lib/flamethrower 2>/dev/null | sort | tr '\n' ' ')" = "$VARLIB_BEFORE" ] \
  && ok "/etc/systemd/system, /run/systemd/system and /var/lib/flamethrower as before" || no "unit directories or /var/lib/flamethrower changed"
finish
