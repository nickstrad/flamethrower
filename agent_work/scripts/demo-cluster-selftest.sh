#!/usr/bin/env bash
# shellcheck disable=SC1090,SC2317,SC2015,SC2016,SC2029,SC2030,SC2031,SC2034,SC2154  # the house `check && ok || no` idiom; stand-in scripts written with single quotes; subshell-scoped variables on purpose; state-file variables
# demo-cluster-selftest.sh — holds the cluster demo's teardown, recovery command and
# judgments (scripts/lib-cluster.sh, scripts/demo-cluster-recover.sh) to the cases they
# must get right, on this host alone. It never contacts the control host: `ssh` and `scp`
# are stand-ins first in PATH that run the command locally in a throwaway home directory
# and can be told to fail, and `docker` there is a stand-in that prints what it is told.
# Everything it creates has a name of its own (flame_selftest_<pid>, flameselftest<pid>,
# selftest-<pid>) under /tmp, /var/lib/flamethrower-demo (state roots and the foreign
# fixtures of case I), /sys/fs/cgroup/flamethrower, /run/systemd/system and nftables
# tables, and is removed by the code under test or, failing that, at exit. It takes no
# gate lock: the launcher of case J is run with a stand-in `flock` that does not take it.
#
#   agent_work/scripts/demo-cluster-selftest.sh      (as root; about 30 s; boots no VM)
#   SELFTEST_CODE=/path/to/another/checkout agent_work/scripts/demo-cluster-selftest.sh
#       holds that checkout's scripts to these cases instead (how a case is shown to fail
#       on the code before a fix; cases that need a function the checkout lacks say so)
#
# Cases (the finding each answers is from Astra's two reviews of chunk n1):
#   A  teardown with failures injected one at a time (finding 2): a node uninstall that
#      fails, a control host that cannot be reached, a control uninstall that fails, a
#      leftover volume, a Docker that does not answer, a directory not marked as the
#      run's. Each time: exit 1, the state file, the release and the remote directory
#      kept; the nftables table gone all the same. Then no failure: exit 0, all gone.
#   B  a shell killed with SIGKILL while its nftables drop rule is in place (finding 2):
#      the table survives, scripts/demo-cluster-recover.sh refuses while the shell lives,
#      and removes table, cgroup and state once it is dead.
#   C  the cgroup-root lock rule (finding 3): only the file named for the run's cgroup
#      root, holding that path, with the cgroup gone and the lock free, is removed.
#   D  an empty attempt cgroup two levels below the unit's cgroup is found (finding 3).
#   E  the re-register judgment fails for a restarted agent (finding 4).
#   F  the CLI wrapper does not run a command it cannot put in the cgroup (finding 5).
#   G  the cache judgments fail for a second image transfer (finding 7).
#   H  the control-host inspection: silence from a failed ssh or Docker is not "clean";
#      a leftover network is found (finding 8).
#   I  the state path and file are trusted only when root alone could have written them
#      (confirm finding 12). Foreign fixtures: a state root or state file of another
#      user; a state root, run directory or state file that is a symbolic link; a state
#      root under a world-writable directory; a state file with a command substitution
#      in a value, and one with a key outside the list. Each is refused by the listing
#      (`demo-cluster-recover.sh`) and by the recovery (`demo-cluster-recover.sh DIR`),
#      nothing in it is executed, and it is left as it was. An untrusted root is not
#      adopted by the creation path either; no script sources or evals a state file.
#   J  the launcher finishes the teardown of the run it launched and of no other
#      (confirm finding 12): a stand-in `make` leaves a dead run's state, beside another
#      dead run's state and a foreign fixture, and only the launched one is recovered.
#   K  the nftables table (confirm finding 2a): an nft that fails every call, and one
#      that lists but cannot delete, are not "the table is gone": exit 1, state kept.
#   L  the directory on the control host (confirm finding 2b): the claim is given up only
#      when the control host answers that nothing was made; an empty directory without
#      the run's marker is never removed.
#   M  the demo script itself (confirm findings 2c, 3 and 5): it records an agent's
#      cgroup root before the line that enables the unit, runs no curl outside in_cli,
#      and plants its leftover canary in no real prefix.
# Prints PASS and FAIL lines and SELFTEST: PASS or SELFTEST: FAIL; exit 0 or 1.
set -u
REPO=$(cd "$(dirname "$0")/../.." && pwd)
CODE=${SELFTEST_CODE:-$REPO}   # the checkout whose scripts are held to the cases
cd "$CODE" || exit 2
REAL_NFT=$(command -v nft); REAL_FLOCK=$(command -v flock)
[ "$(id -u)" = 0 ] || { echo "demo-cluster-selftest: run as root"; exit 2; }
FAIL=0
ok() { echo "  PASS $*"; }
no() { echo "  FAIL $*"; FAIL=1; }
step() { echo "-- $*"; }
T=$(mktemp -d /tmp/flamethrower-cluster-selftest.XXXXXX)
ID=$$
# State roots of this test: beside the demo's own, under the same private parent.
SP=/var/lib/flamethrower-demo
# private_dir DIR...: each made 0700 when absent; one that exists must be a real directory
# of root's with mode 0700, or the test stops without touching it.
private_dir() {
  local d
  for d in "$@"; do
    if [ ! -e "$d" ] && [ ! -L "$d" ]; then mkdir -m 0700 -- "$d" || return 1; fi
    [ ! -L "$d" ] && [ "$(stat -c '%u %a %F' -- "$d")" = "0 700 directory" ] || { echo "demo-cluster-selftest: $d is not a directory of root's with mode 0700; not using it"; return 1; }
  done
}
NFT=flame_selftest_$ID SLICE=flameselftest$ID
CG=/sys/fs/cgroup/flamethrower/selftest-$ID
HOLDERS=()
finalize() {
  local p
  for p in "${HOLDERS[@]}"; do [ "$(readlink "/proc/$p/cwd" 2>/dev/null)" = "$T" ] && kill -KILL "$p" 2>/dev/null; done
  nft list table inet "$NFT" >/dev/null 2>&1 && nft delete table inet "$NFT"
  nft list table inet "${NFT}_b" >/dev/null 2>&1 && nft delete table inet "${NFT}_b"
  rm -rf "/run/systemd/system/flame-selftest-$ID-a.service.d"
  systemctl stop "$SLICE.slice" >/dev/null 2>&1
  find "$CG-cli" "$CG-b-cli" "$CG-u" -depth -type d -exec rmdir {} \; 2>/dev/null
  rm -rf /tmp/flamethrower-demo-cluster.selftest-"$ID"-*
  nft list table inet "${NFT}_k" >/dev/null 2>&1 && nft delete table inet "${NFT}_k"
  chmod 0700 "$SP/selftest-$ID-ww" 2>/dev/null
  rm -rf -- "$SP/selftest-$ID" "$SP/selftest-$ID"-*
  rmdir -- "$SP" 2>/dev/null
  ctl_close 2>/dev/null
  rm -rf "$T"
}
trap finalize EXIT

# ---- stand-ins for the control host ----
FH=$T/home; FB=$T/fakebin; FX=$T/flags
mkdir -p "$FH" "$FB" "$FX" "$T/remote-bin"
cat > "$FB/ssh" <<EOF
#!/usr/bin/env bash
# stand-in ssh: options skipped, the command run locally in $FH; fails when told to
while [ \$# -gt 0 ]; do case "\$1" in -o) shift 2 ;; -O) exit 0 ;; -*) shift ;; *) break ;; esac; done
shift   # the destination
[ -e "$FX/ssh-down" ] && { echo "ssh: connect to host selftest: Connection timed out" >&2; exit 255; }
# the command runs but its reply is lost: once, or every time
if [ -e "$FX/ssh-lost-once" ] || [ -e "$FX/ssh-lost-reply" ]; then
  rm -f "$FX/ssh-lost-once"
  ( cd "$FH" && HOME="$FH" PATH="$T/remote-bin:\$PATH" bash -c "\$*" ) >/dev/null 2>&1
  echo "ssh: connection to host selftest closed" >&2; exit 255
fi
cd "$FH" && HOME="$FH" PATH="$T/remote-bin:\$PATH" exec bash -c "\$*"
EOF
cat > "$FB/scp" <<'EOF'
#!/usr/bin/env bash
exit 0
EOF
cat > "$T/remote-bin/docker" <<EOF
#!/usr/bin/env bash
# stand-in docker on the "control host": prints the file named for the subcommand
[ -e "$FX/docker-down" ] && { echo "Cannot connect to the Docker daemon" >&2; exit 1; }
case "\$1" in ps) cat "$FX/docker-ps" 2>/dev/null ;; volume) cat "$FX/docker-volume" 2>/dev/null ;; network) cat "$FX/docker-network" 2>/dev/null ;; esac
exit 0
EOF
chmod 0755 "$FB/ssh" "$FB/scp" "$T/remote-bin/docker"
export PATH="$FB:$PATH"
export DEMO_STATE_ROOT=$SP/selftest-$ID DEMO_AGENT_LOCK_DIR=$T/locks
private_dir "$SP" || exit 2
mkdir -p "$DEMO_AGENT_LOCK_DIR"
CTL_SSH=fake@selftest W=/tmp SINCE=now VERSION=""
# shellcheck source=scripts/lib-install-demo.sh
. "$CODE/scripts/lib-install-demo.sh"
# shellcheck source=scripts/lib-cluster.sh
. "$CODE/scripts/lib-cluster.sh"
echo "== demo-cluster-selftest (scratch $T, state roots under $SP; the control host is a stand-in: nothing leaves this host)"
[ "$CODE" = "$REPO" ] || echo "   the code under test is $CODE ($(git -C "$CODE" rev-parse --short HEAD 2>/dev/null))"
RECOVER=$CODE/scripts/demo-cluster-recover.sh
has() { declare -F "$1" >/dev/null; }

# make_state TAG: a state directory and the things it says a run made, all throwaway.
# Sets SDIR SFILE RW (the run's scratch) RCTL (its directory on the "control host").
make_state() {
  local tag=$1 i
  SDIR=$DEMO_STATE_ROOT/$tag SFILE=$DEMO_STATE_ROOT/$tag/state
  RW=$(mktemp -d "/tmp/flamethrower-demo-cluster.selftest-$ID-XXXXXX")
  RCTL=$FH/flamethrower-$tag
  private_dir "$SP" "$DEMO_STATE_ROOT" "$SDIR" "$SDIR/rel" || exit 2
  mkdir -p "$T/opt" "$T/etc" "$T/var"
  for kv in "RUNID=$tag" "DEMO_PID=1" "DEMO_PID_START=0" "W=$RW" "REL=$SDIR/rel" "MUTLOG=$SDIR/lab-mutations.log" "CTL_SSH=$CTL_SSH" "ADDR=192.0.2.1" \
    "CTL_DIR=$RCTL" "CTL_REL=$RCTL/rel" "CPREFIX=$RCTL/install" "CCONF=$FH/.config/flamethrower-$tag" "PROJECT=flamethrower-selftest" \
    "NFT=$NFT" "CLI_CG=$CG-cli" "SLICE=$SLICE" \
    "UNIT_0=flame-selftest-$ID-a" "PREFIX_0=$T/opt/a" "ETC_0=$T/etc/a" "STATE_0=$T/var/a" \
    "UNIT_1=flame-selftest-$ID-b" "PREFIX_1=$T/opt/b" "ETC_1=$T/etc/b" "STATE_1=$T/var/b"; do state_put "$SFILE" "${kv%%=*}" "${kv#*=}"; done
}

step "A. teardown with failures injected one at a time (finding 2)"
make_state A
# What the "run" did, each recorded first, as the demo records it.
state_put "$SFILE" DID_slice 1; systemctl start "$SLICE.slice"
state_put "$SFILE" DID_cli_cg 1; mkdir -p "$CG-cli"
state_put "$SFILE" DID_nft 1
nft -f - <<EOF
table inet $NFT {
  chain out { type filter hook output priority filter; policy accept;
    ip daddr 192.0.2.1 tcp dport 9 counter drop
  }
}
EOF
nft list tables | grep -qx "table inet $NFT" && ok "the stand-in run's nftables table, with a drop rule, is in place" || no "could not add the stand-in table"
state_put "$SFILE" DID_dropin_0 1; mkdir -p "/run/systemd/system/flame-selftest-$ID-a.service.d"; echo "[Service]" > "/run/systemd/system/flame-selftest-$ID-a.service.d/$CLUSTER_DROPIN"
state_put "$SFILE" DID_node_0 1; mkdir -p "$T/opt/a" "$T/etc/a" "$T/var/a"; echo "f x" > "$T/opt/a/.install-manifest-node"
cat > "$SDIR/rel/install-node.sh" <<EOF
#!/usr/bin/env bash
# stand-in install-node.sh --uninstall --prefix P
[ -e "$FX/node-uninstall-fails" ] && { echo "install-node: error: stand-in failure"; exit 1; }
rm -rf "\$3" "$T/etc/a" "$T/var/a"; echo "install-node: done"
EOF
chmod 0755 "$SDIR/rel/install-node.sh"
AROOT=$T/cg/unit/agent-selftest-A; state_put "$SFILE" CG_0 "$AROOT"
echo "$AROOT" > "$DEMO_AGENT_LOCK_DIR/$(lock_name "$AROOT").lock"; echo other > "$DEMO_AGENT_LOCK_DIR/0000000000000000.lock"
state_put "$SFILE" DID_ctl_dir 1; mkdir -p "$RCTL/rel" "$RCTL/install" "$FH/.config/flamethrower-A"; echo A > "$RCTL/.demo-cluster-run"
echo "f x" > "$RCTL/install/.install-manifest-control"; echo X=1 > "$FH/.config/flamethrower-A/control.env"
cat > "$RCTL/rel/install-control.sh" <<EOF
#!/usr/bin/env bash
# stand-in install-control.sh --user --prefix P --uninstall --purge
[ -e "$FX/ctl-uninstall-fails" ] && { echo "install-control: error: the stores could not be removed"; exit 1; }
rm -rf "\$3" "$FH/.config/flamethrower-A/control.env"; echo "install-control: done"
EOF
chmod 0755 "$RCTL/rel/install-control.sh"
kept() { [ -f "$SFILE" ] && [ -x "$SDIR/rel/install-node.sh" ] && [ -d "$RW" ]; }
remote_kept() { [ -x "$RCTL/rel/install-control.sh" ] && [ -f "$RCTL/.demo-cluster-run" ]; }
run_td() { cluster_teardown "$SFILE" > "$T/td.out" 2>&1; rc=$?; sed 's/^/  | /' "$T/td.out"; }

touch "$FX/node-uninstall-fails" "$FX/ssh-down"
run_td
[ $rc = 1 ] && kept && remote_kept && [ -f "$T/opt/a/.install-manifest-node" ] && [ -e "$DEMO_AGENT_LOCK_DIR/$(lock_name "$AROOT").lock" ] && ok "node uninstall fails, control host unreachable: exit 1; the state file, the release, the node's manifest and its lock file are kept; nothing removed on the control host" \
  || no "node uninstall fails: exit $rc, kept=$(kept && echo yes || echo no)"
nft list tables | grep -q "$NFT" && no "the nftables table survived a failed teardown" || ok "the nftables table (the cut's drop rule) is gone even though the teardown failed"
grep -q "scripts/demo-cluster-recover.sh $SDIR" "$T/td.out" && ok "the failed teardown names the recovery command" || no "no recovery command in the output"
rm -f "$FX/node-uninstall-fails"
run_td
[ $rc = 1 ] && kept && remote_kept && [ ! -e "$T/opt/a" ] && ok "node uninstall works, control host still unreachable: exit 1; the node is gone; the state and the remote directory are kept" || no "ssh down: exit $rc"
grep -q "cannot reach $CTL_SSH: nothing was removed there" "$T/td.out" && ok "an unreachable control host is said, not read as clean" || no "the unreachable control host was not reported"
rm -f "$FX/ssh-down"; touch "$FX/ctl-uninstall-fails"
run_td
[ $rc = 1 ] && kept && remote_kept && [ -f "$RCTL/install/.install-manifest-control" ] && ok "control uninstall fails: exit 1; the remote release, its uninstaller and the manifest are kept, and the state" || no "control uninstall fails: exit $rc, remote kept=$(remote_kept && echo yes || echo no)"
rm -f "$FX/ctl-uninstall-fails"; echo "volume flamethrower-selftest_pgdata" > "$FX/docker-volume"
run_td
[ $rc = 1 ] && kept && remote_kept && grep -q 'left on the control host: volume flamethrower-selftest_pgdata' "$T/td.out" && ok "control uninstall exits 0 but a volume of the project is left: exit 1, named; the remote directory and the state are kept" || no "leftover volume: exit $rc"
rm -f "$FX/docker-volume"; touch "$FX/docker-down"
run_td
[ $rc = 1 ] && kept && remote_kept && grep -q 'could not be inspected' "$T/td.out" && ok "Docker does not answer on the control host: exit 1 (not inspected is not clean); the remote directory and the state are kept" || no "docker down: exit $rc"
rm -f "$FX/docker-down"; echo someone-else > "$RCTL/.demo-cluster-run"
run_td
[ $rc = 1 ] && kept && [ -d "$RCTL/rel" ] && grep -q "not marked as this run's" "$T/td.out" && ok "the remote directory carries another run's marker: not touched, exit 1" || no "foreign marker: exit $rc"
echo A > "$RCTL/.demo-cluster-run"
run_td
[ $rc = 0 ] && [ ! -e "$SDIR" ] && [ ! -e "$RW" ] && [ ! -e "$RCTL" ] && ok "no failure: exit 0; the remote directory, the scratch directory and the state directory are gone" || no "clean teardown: exit $rc; state $([ -e "$SDIR" ] && echo kept || echo gone), remote $([ -e "$RCTL" ] && echo kept || echo gone)"
[ ! -e "/sys/fs/cgroup/$SLICE.slice" ] && [ ! -e "$CG-cli" ] && [ ! -e "/run/systemd/system/flame-selftest-$ID-a.service.d" ] && ok "the slice, the CLI cgroup and the drop-in are gone" || no "left on this host: slice, cgroup or drop-in"
[ ! -e "$DEMO_AGENT_LOCK_DIR/$(lock_name "$AROOT").lock" ] && [ -e "$DEMO_AGENT_LOCK_DIR/0000000000000000.lock" ] && ok "the run's cgroup-root lock file is removed; another file in the lock directory is not touched" || no "lock files after the teardown: $(ls "$DEMO_AGENT_LOCK_DIR" | tr '\n' ' ')"

step "B. a shell killed with SIGKILL while its drop rule is in place (finding 2)"
make_state B
state_put "$SFILE" NFT "${NFT}_b"; state_put "$SFILE" CLI_CG "$CG-b-cli"; state_put "$SFILE" DID_ctl_dir ""; state_put "$SFILE" MUTLOG "$T/b-mutations.log"
cat > "$T/victim.sh" <<EOF
#!/usr/bin/env bash
# the part of a demo run that matters here: state first, then the table with a drop rule
. "$CODE/scripts/lib-cluster.sh"
trap 'nft delete table inet ${NFT}_b; rmdir $CG-b-cli' EXIT   # as the demo's EXIT trap would
state_put "$SFILE" DEMO_PID \$\$; state_put "$SFILE" DEMO_PID_START "\$(proc_start \$\$)"
state_put "$SFILE" DID_cli_cg 1; mkdir -p "$CG-b-cli"
state_put "$SFILE" DID_nft 1
nft -f - <<NFT
table inet ${NFT}_b {
  chain out { type filter hook output priority filter; policy accept;
    ip daddr 192.0.2.1 tcp dport 9 counter drop
  }
}
NFT
touch "$T/victim.ready"
while :; do sleep 1; done
EOF
( cd "$T" && exec bash "$T/victim.sh" ) > "$T/victim.out" 2>&1 &
VPID=$!; HOLDERS+=("$VPID")
for _ in $(seq 1 50); do [ -e "$T/victim.ready" ] && break; sleep 0.1; done
nft list tables | grep -q "${NFT}_b" && ok "the stand-in run (pid $VPID) has its nftables table with a drop rule in place" || no "the stand-in run did not set up its table: $(cat "$T/victim.out")"
out=$("$RECOVER" "$SDIR" 2>&1); rc=$?
[ $rc = 2 ] && grep -q "still running" <<<"$out" && nft list tables | grep -q "${NFT}_b" && ok "the recovery command refuses while the run's shell is alive (exit 2) and touches nothing" || no "recover against a live run: exit $rc: $out"
[ "$(readlink "/proc/$VPID/cwd")" = "$T" ] && kill -KILL "$VPID"; wait "$VPID" 2>/dev/null
nft list tables | grep -q "${NFT}_b" && [ -d "$CG-b-cli" ] && [ -f "$SFILE" ] && ok "after SIGKILL the shell's EXIT trap did not run: the table with its drop rule, the cgroup and the state file are still there" || no "the killed shell left nothing to recover (the test proves nothing)"
"$RECOVER" | sed 's/^/  | /'
out=$("$RECOVER" "$SDIR" 2>&1); rc=$?
sed 's/^/  | /' <<<"$out"
grep -q "demo-cluster-recover.sh $SDIR" "$T/b-mutations.log" 2>/dev/null && ok "the recovery command adds its own entry to the run's list of control-host commands" || no "the recovery command wrote nothing to the run's list of control-host commands"
[ $rc = 0 ] && ! nft list tables | grep -q "${NFT}_b" && [ ! -e "$CG-b-cli" ] && [ ! -e "$SDIR" ] && ok "scripts/demo-cluster-recover.sh, run with no help from the dead shell: exit 0; the table, the cgroup and the state are gone" || no "recovery after SIGKILL: exit $rc"
rm -rf "$RW"

step "C. the cgroup-root lock rule (finding 3)"
L=$DEMO_AGENT_LOCK_DIR
r1=$T/cg/gone-1; r2=$T/cg/gone-2; r3=$T/cg/gone-3; r4=$T/cg/alive; mkdir -p "$r4"
echo "$r1" > "$L/$(lock_name "$r1").lock"
echo "$r2" > "$L/$(lock_name "$r2").lock"
echo "/some/other/root" > "$L/$(lock_name "$r3").lock"
echo "$r4" > "$L/$(lock_name "$r4").lock"
( cd "$T" && exec flock -x "$L/$(lock_name "$r2").lock" sleep 60 ) & HP=$!; HOLDERS+=("$HP"); sleep 0.3
o=$(lock_sweep "$r1"); c1=$?; ok1=$([ $c1 = 0 ] && [ ! -e "$L/$(lock_name "$r1").lock" ] && echo y)
[ -n "$ok1" ] && ok "named for the root, holding its path, the cgroup gone, the lock free: removed ($o)" || no "a free lock of the run was not removed: $o"
o=$(lock_sweep "$r2"); c=$?; [ $c = 1 ] && [ -e "$L/$(lock_name "$r2").lock" ] && ok "held by a live process (pid $HP): kept (${o##*: })" || no "a held lock was removed: $o"
o=$(lock_sweep "$r3"); c=$?; [ $c = 1 ] && [ -e "$L/$(lock_name "$r3").lock" ] && ok "its content names another root: kept (${o##*: })" || no "a lock with other content was removed: $o"
o=$(lock_sweep "$r4"); c=$?; [ $c = 1 ] && [ -e "$L/$(lock_name "$r4").lock" ] && ok "its cgroup root still exists: kept (${o##*: })" || no "a lock whose cgroup exists was removed: $o"
[ -e "$L/0000000000000000.lock" ] && ok "a file the rule was never asked about is still there" || no "an unrelated lock file is gone"
[ "$(readlink "/proc/$HP/cwd")" = "$T" ] && kill -KILL "$HP"; wait "$HP" 2>/dev/null
want=$(printf '%s' "/sys/fs/cgroup/system.slice/flame-agent.service/agent-cluster-233355_3868131-1" | sha256sum | cut -c1-16)
[ "$(lock_name /sys/fs/cgroup/system.slice/flame-agent.service/agent-cluster-233355_3868131-1)" = c4a637f14abf8162 ] && ok "lock_name gives the name the agent gave a real lock (c4a637f14abf8162, from the 2026-12-25 acceptance run)" || no "lock_name: $want"

step "D. an empty attempt cgroup is found where the agent makes it (finding 3)"
U=$CG-u; mkdir -p "$U/agent-node/attempt-empty"
old=$(ls -d "$U"/attempt-* 2>/dev/null | tr '\n' ' ')
new=$(attempt_cgroups "$U")
[ -z "$old" ] && echo "  (the pre-repair expression, ls -d <unit cgroup>/attempt-*, finds: '${old}' — one directory too high)"
[ "$new" = "$U/agent-node/attempt-empty" ] && ok "attempt_cgroups finds the empty cgroup $new" || no "attempt_cgroups found '$new'"
rmdir "$U/agent-node/attempt-empty"; [ -z "$(attempt_cgroups "$U")" ] && ok "and nothing once it is removed" || no "attempt_cgroups still finds something"
rmdir "$U/agent-node" "$U"

step "E. the re-register judgment after the link cut (finding 4)"
j=$(cut_judge 100:5000:0 100:5000:0 200:6000:1 200:6000:1 0 0 sA sB sC sD 1)
[ -z "$j" ] && ok "same processes, both ACTIVE, new sessions, a self-fence line in the cut: holds" || no "the good case fails: $j"
j=$(cut_judge 100:5000:0 150:9000:1 200:6000:1 200:6000:1 0 0 sA sB sC sD 1)
grep -q 'restarted, not reconnected' <<<"$j" && ok "an agent that crashed and was restarted by systemd (new sessions all the same): fails (${j%%:*})" || no "a restarted agent passes: '$j'"
echo "  (the pre-repair check asked only for new session IDs and more 'registered' lines, which a restarted agent also gives)"
j=$(cut_judge 100:5000:0 100:5000:0 200:6000:1 200:6000:1 0 1 sA sB sC sD 1); grep -q 'node 1 was not ACTIVE' <<<"$j" && ok "the second node's wait timed out: fails" || no "a failed ACTIVE wait passes: '$j'"
j=$(cut_judge 100:5000:0 100:5000:0 200:6000:1 200:6000:1 0 0 sA sA sC sD 1); grep -q 'kept session' <<<"$j" && ok "a node that kept its session: fails" || no "an unchanged session passes: '$j'"
j=$(cut_judge 100:5000:0 100:5000:0 200:6000:1 200:6000:1 0 0 "" sB sC sD 1); grep -q 'no session ID before' <<<"$j" && ok "no session ID read before the cut: fails" || no "a missing old session passes: '$j'"
j=$(cut_judge 100:5000:0 100:5000:0 200:6000:1 200:6000:1 0 0 sA sB sC sD 0); grep -q 'no self-fencing line' <<<"$j" && ok "no self-fence line since the cut began: fails" || no "a cut without a self-fence line passes: '$j'"

step "F. the CLI wrapper and its cgroup (finding 5)"
mkdir -p "$CG-cli"
printf '#!/bin/sh\ntouch %s\ncat /proc/self/cgroup\n' "$T/real.ran" > "$T/real"; chmod 0755 "$T/real"
cli_wrapper "$T/w-bad" "/sys/fs/cgroup/flamethrower/selftest-$ID-nonexistent" "$T/join-failed" "$T/real"
"$T/w-bad" node ls >/dev/null 2>&1; rc=$?
[ $rc = 125 ] && [ ! -e "$T/real.ran" ] && [ "$(wc -l < "$T/join-failed")" = 1 ] && ok "a cgroup it cannot join: the command is not run, exit 125, one line in the marker file ($(cut -d' ' -f2- "$T/join-failed"))" || no "wrapper with a bad cgroup: exit $rc, ran=$([ -e "$T/real.ran" ] && echo yes || echo no)"
cli_wrapper "$T/w-good" "$CG-cli" "$T/join-failed" "$T/nonexistent" "$T/real"
o=$("$T/w-good"); rc=$?
[ $rc = 0 ] && grep -q "flamethrower/selftest-$ID-cli" <<<"$o" && [ "$(wc -l < "$T/join-failed")" = 1 ] && ok "a cgroup it can join: the first executable given runs inside it (${o##*::})" || no "wrapper with a good cgroup: exit $rc: $o"
rmdir "$CG-cli"

step "G. the cache judgments (finding 7)"
st="k:11:1700000000:5 r:12:1700000000:9 "
[ -z "$(cache_judge cold 100 150 "" "$st")" ] && ok "cold: absent before, present after, the image's bytes arrived: holds" || no "cold good case fails"
[ -n "$(cache_judge cold 100 150 "$st" "$st")" ] && ok "cold: the files were already cached before the first job: fails" || no "a warm 'cold' job passes"
[ -n "$(cache_judge cold 100 40 "" "$st")" ] && ok "cold: fewer bytes than the image arrived: fails" || no "a cold job without the transfer passes"
[ -n "$(cache_judge cold 100 150 "" "")" ] && ok "cold: nothing in the cache afterwards: fails" || no "an empty cache after the cold job passes"
[ -z "$(cache_judge warm 100 2000 "$st" "$st")" ] && ok "warm: the same files, a few bytes from the store: holds" || no "warm good case fails"
[ -n "$(cache_judge warm 200000000 111388440 "$st" "$st")" ] && ok "warm: an image's worth of bytes arrived again: fails (both jobs would still have succeeded)" || no "a second image transfer passes"
[ -n "$(cache_judge warm 100 2000 "$st" "k:99:1700000050:5 r:12:1700000000:9 ")" ] && ok "warm: a cached file was replaced (new inode and time): fails" || no "a replaced cache file passes"

step "H. inspecting the control host (finding 8)"
P=$FH/h-install; C=$FH/.config/h
i=$(ctl_inspect "$P" "$C" flamethrower-selftest "$FH/h-dir" 1)
inspect_ok "$i" && [ -z "$(inspect_found "$i")" ] && ok "a clean host: inspected to the end, nothing found" || no "clean host: '$i'"
touch "$FX/ssh-down"; i=$(ctl_inspect "$P" "$C" flamethrower-selftest 2>/dev/null)
! inspect_ok "$i" && [ -z "$i" ] && ok "ssh fails: the output is empty and is not accepted as an inspection (the pre-repair check read empty output as clean)" || no "a failed ssh reads as inspected: '$i'"
rm -f "$FX/ssh-down"; touch "$FX/docker-down"; i=$(ctl_inspect "$P" "$C" flamethrower-selftest 2>/dev/null)
! inspect_ok "$i" && ok "Docker does not answer: not accepted as an inspection" || no "a failed docker reads as inspected: '$i'"
rm -f "$FX/docker-down"; echo "network flamethrower-selftest_default" > "$FX/docker-network"; mkdir -p "$FH/h-dir"
i=$(ctl_inspect "$P" "$C" flamethrower-selftest "$FH/h-dir")
inspect_ok "$i" && [ "$(inspect_found "$i" | tr '\n' ' ')" = "$FH/h-dir network flamethrower-selftest_default " ] && ok "a leftover directory and a leftover network of the project are both found ($(inspect_found "$i" | tr '\n' ' '))" || no "leftovers: '$i'"
rm -f "$FX/docker-network"
python3 -c 'import socket,time; s=socket.socket(); s.bind(("127.0.0.1",0)); s.listen(1); print(s.getsockname()[1], flush=True); time.sleep(20)' > "$T/port" &
LP=$!; for _ in $(seq 1 30); do [ -s "$T/port" ] && break; sleep 0.1; done
i=$(ctl_inspect "$P" "$C" flamethrower-selftest "$(cat "$T/port")")
grep -q "^listening 127.0.0.1:$(cat "$T/port")\$" <<<"$i" && ok "a port something listens on is found ($(inspect_found "$i" | grep listening))" || no "a listening port was not found: '$i'"
kill "$LP" 2>/dev/null; wait "$LP" 2>/dev/null

# ---- foreign fixtures (confirm finding 12) ----
# fx_state DIR [EXTRA-LINE [FILE]]: a state file in DIR that says a dead run did nothing: valid
# in every respect, so that a refusal is for the one thing a fixture gets wrong.
MARK=$T/fx-executed
fx_state() {
  ( umask 077
    printf '%s\n' "RUNID=$(basename "$1")" "DEMO_PID=1" "DEMO_PID_START=0" "W=/tmp/flamethrower-demo-cluster.selftest-$ID-fx" "REL=$1/rel" \
      "MUTLOG=$T/fx-mutations.log" "CTL_SSH=$CTL_SSH" "ADDR=192.0.2.1" \
      "UNIT_0=flame-selftest-$ID-fx0" "PREFIX_0=$T/fx/p0" "ETC_0=$T/fx/e0" "STATE_0=$T/fx/s0" \
      "UNIT_1=flame-selftest-$ID-fx1" "PREFIX_1=$T/fx/p1" "ETC_1=$T/fx/e1" "STATE_1=$T/fx/s1" ${2:+"$2"} > "${3:-$1/state}" )
}
fx_snap() { { stat -c '%u %a %F' -- "$1" "$2" "$2/state" 2>&1; sha256sum < "$2/state" 2>&1; } | tr '\n' ' '; }
# fx_refused NAME ROOT RUNDIR REASON: both ways in. The listing (no argument) and the
# recovery (RUNDIR) must each exit nonzero, name REASON, offer or do no teardown, execute
# nothing, and leave the fixture as it was.
fx_refused() {
  local name=$1 root=$2 rdir=$3 reason=$4 before out rc
  before=$(fx_snap "$root" "$rdir"); rm -f "$MARK"
  out=$(DEMO_STATE_ROOT=$root "$RECOVER" 2>&1); rc=$?
  if [ $rc != 0 ] && grep -qE "$reason" <<<"$out" && ! grep -q 'to finish its teardown' <<<"$out" && [ ! -e "$MARK" ] && [ "$(fx_snap "$root" "$rdir")" = "$before" ]; then
    ok "$name, listing: refused (exit $rc: $(grep -m1 -oE "$reason" <<<"$out")); nothing executed, the fixture as it was"
  else no "$name, listing: exit $rc, executed=$([ -e "$MARK" ] && echo yes || echo no), unchanged=$([ "$(fx_snap "$root" "$rdir")" = "$before" ] && echo yes || echo no): $(head -2 <<<"$out" | tr '\n' ' ')"; fi
  before=$(fx_snap "$root" "$rdir"); rm -f "$MARK"
  out=$(DEMO_STATE_ROOT=$root "$RECOVER" "$rdir" 2>&1); rc=$?
  if [ $rc = 2 ] && grep -qE "$reason" <<<"$out" && ! grep -q 'RECOVERY: DONE' <<<"$out" && [ ! -e "$MARK" ] && [ "$(fx_snap "$root" "$rdir")" = "$before" ]; then
    ok "$name, recovery: refused (exit 2: $(grep -m1 -oE "$reason" <<<"$out")); nothing executed, the fixture as it was"
  else no "$name, recovery: exit $rc, executed=$([ -e "$MARK" ] && echo yes || echo no), unchanged=$([ "$(fx_snap "$root" "$rdir")" = "$before" ] && echo yes || echo no): $(tail -1 <<<"$out")"; fi
  rm -f "$MARK"
}
# fx_not_adopted NAME ROOT: the creation path (what the demo calls before it writes
# state) refuses ROOT and changes nothing about it.
fx_not_adopted() {
  local before after rc
  has state_root_create || { no "$1, creation: this code has no check before it creates state under a root (state_root_create)"; return; }
  before=$(stat -c '%u %a %F %N' -- "$2" "${2%/*}" 2>&1)
  ( CLUSTER_STATE_ROOT=$2; state_root_create ) >/dev/null 2>&1; rc=$?
  after=$(stat -c '%u %a %F %N' -- "$2" "${2%/*}" 2>&1)
  [ $rc = 1 ] && [ "$before" = "$after" ] && ok "$1, creation: the root is refused as it is, not chown-ed, chmod-ed or replaced" || no "$1, creation: exit $rc; before '$before' after '$after'"
}

step "I. a state path or file that root alone did not write is refused, on the listing and on the recovery (confirm finding 12)"
private_dir "$SP" || exit 2
F=$SP/selftest-$ID
# 1. not owned by the effective uid: the state root, then only the state file.
private_dir "$F-own" "$F-own/r1" && fx_state "$F-own/r1" && chown -R nobody: "$F-own"
fx_refused "a state root owned by another user (nobody)" "$F-own" "$F-own/r1" 'owned by uid [0-9]+, not by the effective uid'
fx_not_adopted "a state root owned by another user" "$F-own"
private_dir "$F-ownf" "$F-ownf/r1" && fx_state "$F-ownf/r1" && chown nobody: "$F-ownf/r1/state"
fx_refused "a state file owned by another user, in directories of root's" "$F-ownf" "$F-ownf/r1" 'state is owned by uid [0-9]+, not by the effective uid'
# 2. symbolic links: the root, a run directory, the state file.
private_dir "$F-real" "$F-real/r1" && fx_state "$F-real/r1" && ln -s "$F-real" "$F-link"
fx_refused "a state root that is a symbolic link to a good one" "$F-link" "$F-link/r1" 'is a symbolic link'
fx_not_adopted "a state root that is a symbolic link" "$F-link"
private_dir "$F-linkd" && ln -s "$F-real/r1" "$F-linkd/r1"
fx_refused "a run directory that is a symbolic link" "$F-linkd" "$F-linkd/r1" 'r1 is a symbolic link'
private_dir "$F-linkf" "$F-linkf/r1" && fx_state "$F-linkf/r1" "" "$T/elsewhere-state" && ln -s "$T/elsewhere-state" "$F-linkf/r1/state"
fx_refused "a state file that is a symbolic link" "$F-linkf" "$F-linkf/r1" 'state is a symbolic link'
# 3. a world-writable parent: the root's own parent, and a directory further up (/tmp).
private_dir "$F-ww" "$F-ww/root" "$F-ww/root/r1" && fx_state "$F-ww/root/r1" && chmod 1777 "$F-ww"
fx_refused "a state root whose parent is world-writable (mode 1777)" "$F-ww/root" "$F-ww/root/r1" 'has mode 1777, not 0700'
fx_not_adopted "a state root whose parent is world-writable" "$F-ww/root"
( umask 077; mkdir -p "$T/up/parent/root/r1" ) && fx_state "$T/up/parent/root/r1"
fx_refused "a state root under /tmp (world-writable further up)" "$T/up/parent/root" "$T/up/parent/root/r1" '/tmp \(mode 1777\) is writable by group or others'
# the old default location, where anyone could have made the root first
out=$(DEMO_STATE_ROOT=/var/tmp/flamethrower-demo-cluster-selftest-$ID/cluster "$RECOVER" "/var/tmp/flamethrower-demo-cluster-selftest-$ID/cluster/r1" 2>&1); rc=$?
[ $rc = 2 ] && grep -q '/var/tmp (mode 1777) is writable by group or others' <<<"$out" && ok "a state root under /var/tmp: refused for /var/tmp itself, before anything under it is looked at" || no "a state root under /var/tmp: exit $rc: $out"
# 4. content: a command substitution in a value; a key that is not in the list.
private_dir "$F-cmd" "$F-cmd/r1" && fx_state "$F-cmd/r1" "ADDR=\$(touch $MARK)"
fx_refused "a state file with a command substitution in a value" "$F-cmd" "$F-cmd/r1" 'line [0-9]+: the value of ADDR has a character outside'
private_dir "$F-key" "$F-key/r1" && fx_state "$F-key/r1" "PWNED=1"
fx_refused "a state file with a key outside the list" "$F-key" "$F-key/r1" 'line [0-9]+: a key that is not in the list of state keys'
private_dir "$F-bt" "$F-bt/r1" && fx_state "$F-bt/r1" "CTL_DIR=/home/x/\`touch $MARK\`"
fx_refused "a state file with a backquoted command in a value" "$F-bt" "$F-bt/r1" 'line [0-9]+: the value of CTL_DIR has a character outside'
private_dir "$F-rel" "$F-rel/r1" && fx_state "$F-rel/r1" "REL=$T/elsewhere"
fx_refused "a state file whose REL (where the uninstaller is run from) is not its own directory's" "$F-rel" "$F-rel/r1" 'its REL is not'
# A directory outside the state root, given by path.
( umask 077; mkdir -p "$T/outside/r1" ) && fx_state "$T/outside/r1"
before=$(fx_snap "$T/outside" "$T/outside/r1"); out=$("$RECOVER" "$T/outside/r1" 2>&1); rc=$?
[ $rc = 2 ] && grep -q 'directly under the state root' <<<"$out" && [ "$(fx_snap "$T/outside" "$T/outside/r1")" = "$before" ] && ok "a state directory outside the state root, given by path: refused (exit 2), as it was" || no "a directory outside the state root: exit $rc: $(tail -1 <<<"$out")"
# The good case of the same paths: a root that is not there is made 0700, and used.
if has state_root_create; then
  ( CLUSTER_STATE_ROOT=$F-new/deeper/cluster; state_root_create ) >/dev/null 2>&1; rc=$?
  [ $rc = 1 ] && [ ! -e "$F-new" ] && ok "creation: nothing above the root's parent is made (no mkdir -p up the tree): a root two levels below a missing directory is refused" || no "creation of $F-new/deeper/cluster: exit $rc"
  ( CLUSTER_STATE_ROOT=$SP/selftest-$ID-made; state_root_create ) >/dev/null 2>&1; rc=$?
  [ $rc = 0 ] && [ "$(stat -c '%u %a %F' "$SP/selftest-$ID-made")" = "0 700 directory" ] && ok "creation: an absent root under the private parent is made, mode 0700, root's" || no "creation of an absent root: exit $rc"
  w=$(state_put "$T/put-test" ADDR 'a b' 2>&1); rc=$?
  [ $rc = 1 ] && [ ! -e "$T/put-test" ] && ok "state_put writes nothing for a value the reader would refuse (${w#state_put: })" || no "state_put accepted a value with a space"
  state_put "$T/put-test" NOT_A_KEY 1 2>/dev/null; [ $? = 1 ] && [ ! -e "$T/put-test" ] && ok "state_put writes nothing for a key outside the list" || no "state_put accepted an unknown key"
else no "creation and state_put: this code has neither state_root_create nor a checked state_put"; fi
# No script evaluates a state file: the only files sourced are the three libraries, by name.
bad=$(grep -nE '(^|[;&|({[:space:]])(\.|source)[[:space:]]+["$/~]' "$CODE/scripts/lib-cluster.sh" "$CODE/scripts/demo-cluster.sh" "$CODE/scripts/demo-cluster-recover.sh" "$CODE/agent_work/scripts/run-demo-cluster.sh" \
  | grep -vE ':[0-9]+:[[:space:]]*#' | grep -vE '^[^:]+:[0-9]+:\. "\$\(dirname "\$0"\)/lib-(demo|install-demo|cluster)\.sh"$' | grep -vE 'ctl "set -a; \. \$CENV; set \+a; ')
ev=$(grep -nE '(^|[;&|({[:space:]])eval[[:space:]]' "$CODE/scripts/lib-cluster.sh" "$CODE/scripts/demo-cluster.sh" "$CODE/scripts/demo-cluster-recover.sh" "$CODE/agent_work/scripts/run-demo-cluster.sh" | grep -vE ':[0-9]+:[[:space:]]*#')
[ -z "$bad" ] && [ -z "$ev" ] && ok "the demo, its library, the recovery command and the launcher source only lib-demo.sh, lib-install-demo.sh and lib-cluster.sh by name, and none uses eval (the demo's ctl lines that read control.env do so on the control host, as the control user there)" \
  || no "a script sources something other than the three libraries, or uses eval: $(printf '%s\n%s' "$bad" "$ev" | sed -E 's#^.*/([^/]+:[0-9]+):.*#\1#' | tr '\n' ' ')"

step "J. the launcher recovers the run it launched and no other (confirm finding 12)"
LR=$SP/selftest-$ID-launch; mkdir -p "$T/launchbin"
private_dir "$LR" "$LR/other" "$LR/evil" && fx_state "$LR/other" && fx_state "$LR/evil" "ADDR=\$(touch $MARK)"
cat > "$T/launchbin/make" <<EOF
#!/usr/bin/env bash
# stand-in make demo-cluster: a demo that wrote its state and died before its teardown
d=\$DEMO_STATE_ROOT/\${DEMO_RUN_ID:-launched}
( umask 077; mkdir "\$d" && printf '%s\n' "RUNID=\$(basename "\$d")" DEMO_PID=1 DEMO_PID_START=0 "W=/tmp/flamethrower-demo-cluster.selftest-$ID-fx" "REL=\$d/rel" "MUTLOG=$T/fx-mutations.log" "CTL_SSH=$CTL_SSH" ADDR=192.0.2.1 > "\$d/state" )
echo "\$d" > "$T/launched-dir"; echo "stand-in make: the demo died, leaving \$d"; exit 1
EOF
cat > "$T/launchbin/flock" <<EOF
#!/usr/bin/env bash
# stand-in flock: the gate lock is not taken (the gate may be what runs this test)
if [ "\$1" = /run/lock/flamethrower-gate.lock ]; then shift; exec "\$@"; fi
exec "$REAL_FLOCK" "\$@"
EOF
chmod 0755 "$T/launchbin/make" "$T/launchbin/flock"
b_other=$(fx_snap "$LR" "$LR/other"); b_evil=$(fx_snap "$LR" "$LR/evil"); rm -f "$MARK"
( cd "$CODE" && DEMO_STATE_ROOT=$LR PATH="$T/launchbin:$PATH" agent_work/scripts/run-demo-cluster.sh "$T/launch" t1 ) | sed 's/^/  | /'
for _ in $(seq 1 300); do [ -s "$T/launch/demo-cluster-t1.exit" ] && break; sleep 0.2; done
sed 's/^/  | /' "$T/launch/demo-cluster-t1.log" 2>/dev/null
LD=$(cat "$T/launched-dir" 2>/dev/null)
[ "$(cat "$T/launch/demo-cluster-t1.exit" 2>/dev/null)" = 1 ] && [ -n "$LD" ] && [ ! -e "$LD" ] && [ "$(grep -c 'RECOVERY: DONE' "$T/launch/demo-cluster-t1.log")" = 1 ] \
  && ok "the launched run ($(basename "${LD:-?}")) left its state; the launcher ran the recovery for it, once, and wrote make's exit status (1)" \
  || no "the launcher did not finish its own run: exit file '$(cat "$T/launch/demo-cluster-t1.exit" 2>/dev/null)', launched dir '${LD:-none}' $([ -n "$LD" ] && [ -e "$LD" ] && echo kept || echo gone), recoveries $(grep -c 'RECOVERY: DONE' "$T/launch/demo-cluster-t1.log" 2>/dev/null)"
[ "$(fx_snap "$LR" "$LR/other")" = "$b_other" ] && ok "another dead run's state in the same root is as it was: the launcher did not recover a run it did not launch" || no "the launcher recovered (or changed) another run's state: $LR/other"
[ "$(fx_snap "$LR" "$LR/evil")" = "$b_evil" ] && [ ! -e "$MARK" ] && ok "a foreign fixture in the same root was not read: nothing executed, as it was" || no "the launcher consumed a foreign fixture: executed=$([ -e "$MARK" ] && echo yes || echo no)"
rm -f "$MARK"

step "K. the nftables table is gone only when nft said so (confirm finding 2a)"
make_state K
state_put "$SFILE" NFT "${NFT}_k"; state_put "$SFILE" DID_ctl_dir ""; state_put "$SFILE" DID_nft 1
nft -f - <<EOF
table inet ${NFT}_k {
  chain out { type filter hook output priority filter; policy accept;
    ip daddr 192.0.2.1 tcp dport 9 counter drop
  }
}
EOF
mkdir -p "$T/nft-fails" "$T/nft-nodelete"
printf '#!/bin/sh\necho "Error: Could not process rule: Operation not permitted" >&2\nexit 1\n' > "$T/nft-fails/nft"
printf '#!/bin/sh\ncase "$1" in delete) echo "Error: Could not process rule: Device or resource busy" >&2; exit 1 ;; esac\nexec %s "$@"\n' "$REAL_NFT" > "$T/nft-nodelete/nft"
chmod 0755 "$T/nft-fails/nft" "$T/nft-nodelete/nft"
( PATH="$T/nft-fails:$PATH"; cluster_teardown "$SFILE" ) > "$T/td.out" 2>&1; rc=$?; sed 's/^/  | /' "$T/td.out"
[ $rc = 1 ] && [ -f "$SFILE" ] && "$REAL_NFT" list tables | grep -qx "table inet ${NFT}_k" && ok "nft fails every call while the table with its drop rule is there: exit 1, no PASS for the table, the state file kept" \
  || no "nft fails every call: exit $rc, state $([ -f "$SFILE" ] && echo kept || echo deleted), the table is $("$REAL_NFT" list tables | grep -qx "table inet ${NFT}_k" && echo "still there, now with no record of it" || echo gone)"
if [ -f "$SFILE" ]; then
  ( PATH="$T/nft-nodelete:$PATH"; cluster_teardown "$SFILE" ) > "$T/td.out" 2>&1; rc=$?; sed 's/^/  | /' "$T/td.out"
  [ $rc = 1 ] && [ -f "$SFILE" ] && grep -q "table inet ${NFT}_k is still on this host" "$T/td.out" && ok "nft lists but cannot delete: exit 1, the table named as still there, the state file kept" || no "nft cannot delete: exit $rc"
  run_td
  [ $rc = 0 ] && [ ! -e "$SDIR" ] && ! "$REAL_NFT" list tables | grep -q "${NFT}_k" && ok "nft works: the table is deleted, seen gone in a listing that ran, and only then is the state removed" || no "nft works: exit $rc"
else no "the state file is gone: the working-nft half of this case cannot run"; fi
rm -rf "$RW"

step "L. the run's directory on the control host (confirm finding 2b)"
make_state L; state_put "$SFILE" DID_ctl_dir ""
did_ctl() { state_open "$SFILE" >/dev/null 2>&1; echo "${CST[DID_ctl_dir]:-}"; }
if has ctl_dir_claim; then
  touch "$FX/ssh-lost-once"
  ctl_dir_claim "$SFILE" "$RCTL" L > "$T/claim.out" 2>&1; rc=$?
  [ $rc = 1 ] && [ "$(did_ctl)" = 1 ] && [ "$(cat "$RCTL/.demo-cluster-run" 2>/dev/null)" = L ] && ok "the mkdir ran on the control host but its reply was lost: the claim is kept (the directory and the marker are there)" || no "lost reply: exit $rc, DID_ctl_dir='$(did_ctl)'"
  run_td
  [ $rc = 0 ] && [ ! -e "$RCTL" ] && [ ! -e "$SDIR" ] && ok "and the teardown, finding the run's marker, removes that directory: exit 0" || no "teardown after a lost reply: exit $rc"
  rm -rf "$RW"; make_state L; state_put "$SFILE" DID_ctl_dir ""
  touch "$FX/ssh-down"
  ctl_dir_claim "$SFILE" "$RCTL" L > "$T/claim.out" 2>&1; rc=$?
  [ $rc = 1 ] && [ "$(did_ctl)" = 1 ] && ok "the control host cannot be reached at all: no answer is not proof, the claim is kept" || no "ssh down: exit $rc, DID_ctl_dir='$(did_ctl)'"
  rm -f "$FX/ssh-down"
  mkdir "$RCTL"
  ctl_dir_claim "$SFILE" "$RCTL" L > "$T/claim.out" 2>&1; rc=$?
  [ $rc = 1 ] && [ "$(did_ctl)" = 1 ] && ok "the directory is already there (the exclusive mkdir fails): the claim is kept, for the teardown to look at the marker" || no "existing directory: exit $rc, DID_ctl_dir='$(did_ctl)'"
  rmdir "$RCTL"
  ctl_dir_claim "$SFILE" "$FH/no-such-parent/dir" L > "$T/claim.out" 2>&1; rc=$?
  [ $rc = 1 ] && [ -z "$(did_ctl)" ] && grep -q 'nothing was made there' "$T/claim.out" && ok "the mkdir fails and the control host answers that the path is absent: only then is the claim given up" || no "affirmative absence: exit $rc, DID_ctl_dir='$(did_ctl)'"
else no "this code has no ctl_dir_claim: the demo clears its claim on any nonzero ssh return"; fi
state_put "$SFILE" DID_ctl_dir 1; mkdir -p "$RCTL"
run_td
[ $rc = 1 ] && [ -d "$RCTL" ] && [ -f "$SFILE" ] && ok "an empty directory without the run's marker: not removed, exit 1, the state kept" || no "an empty unmarked directory: exit $rc, the directory is $([ -d "$RCTL" ] && echo kept || echo removed)"
rmdir "$RCTL" 2>/dev/null
if [ -f "$SFILE" ]; then run_td; [ $rc = 0 ] && [ ! -e "$SDIR" ] && ok "once a person has removed it, the same teardown finishes: exit 0" || no "teardown after the directory was removed by hand: exit $rc"; fi
rm -rf "$RW"

step "M. the demo script: the lock path before the unit, every curl in the CLI's cgroup, the canary away from real prefixes (confirm findings 3, 5, 2c)"
D=$CODE/scripts/demo-cluster.sh
l_cg=$(grep -n 'state_put "$SFILE" "CG_$i"' "$D" | head -1 | cut -d: -f1); l_inst=$(grep -n '"$REL/install-node.sh" --control-url' "$D" | head -1 | cut -d: -f1)
[ -n "$l_cg" ] && [ -n "$l_inst" ] && [ "$l_cg" -lt "$l_inst" ] && ok "node_install records the agent's cgroup root (line $l_cg) before the installer that enables the unit (line $l_inst)" || no "the cgroup root is recorded at line ${l_cg:-?}, the installer runs at line ${l_inst:-?}: a shell that dies between them leaves a lock file the teardown does not know"
bare=$(grep -nE '(^|[^_[:alnum:]])curl[[:space:]]' "$D" | grep -vE '^[0-9]+:[[:space:]]*#' | grep -vE 'in_cli curl|CLI and curl call|\(curl in the CLI' | cut -d: -f1 | tr '\n' ' ')
[ -z "$bare" ] && ok "every curl the demo runs is run through in_cli (which does not run it outside the CLI's cgroup)" || no "curl outside in_cli at line(s) $bare of scripts/demo-cluster.sh, while the verdict says every curl call ran in the CLI's cgroup"
plant=$(grep -nE '(mkdir( -[a-z]+)*|>>?) *"\$\{A_(PREFIX|ETC|STATE)\[' "$D" | cut -d: -f1 | tr '\n' ' ')
[ -z "$plant" ] && ok "the demo itself creates nothing in an agent's real prefix, configuration or state directory (the leftover canary is under the run's scratch)" || no "the demo creates something in a real install path at line(s) $plant"
if has lock_sweep; then
  make_state M; state_put "$SFILE" DID_ctl_dir ""
  MROOT=$T/cg/unit/agent-selftest-M; state_put "$SFILE" CG_0 "$MROOT"; state_put "$SFILE" DID_node_0 1
  echo "$MROOT" > "$DEMO_AGENT_LOCK_DIR/$(lock_name "$MROOT").lock"
  run_td
  [ $rc = 0 ] && [ ! -e "$DEMO_AGENT_LOCK_DIR/$(lock_name "$MROOT").lock" ] && ok "a run that died with only the cgroup root recorded and the agent's lock taken: the teardown removes that lock file" || no "lock of a run that died before the live path was read: exit $rc"
  rm -rf "$RW"
fi

step "after: nothing of the selftest on this host"
left=""
nft list tables | grep -q "flame_selftest_$ID" && left="$left nft-table"
for p in "/sys/fs/cgroup/$SLICE.slice" "$CG-cli" "$CG-b-cli" "$CG-u" "/run/systemd/system/flame-selftest-$ID-a.service.d" "$DEMO_STATE_ROOT"; do [ -e "$p" ] && left="$left $p"; done
[ -z "$left" ] && ok "no nftables table, slice, cgroup, drop-in or state directory of the selftest (nft list tables: $(nft list tables | wc -l) tables, none of this test's); the fixtures of case I are removed at exit" || no "left:$left"
[ $FAIL = 0 ] && echo "SELFTEST: PASS" || echo "SELFTEST: FAIL"
exit $FAIL
