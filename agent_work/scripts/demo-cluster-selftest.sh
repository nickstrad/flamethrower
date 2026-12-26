#!/usr/bin/env bash
# shellcheck disable=SC1090,SC2317,SC2015,SC2016,SC2029,SC2030,SC2031,SC2034,SC2154  # the house `check && ok || no` idiom; stand-in scripts written with single quotes; subshell-scoped variables on purpose; state-file variables
# demo-cluster-selftest.sh — holds the cluster demo's teardown, recovery command and
# judgments (scripts/lib-cluster.sh, scripts/demo-cluster-recover.sh) to the cases they
# must get right, on this host alone. It never contacts the control host: `ssh` and `scp`
# are stand-ins first in PATH that run the command locally in a throwaway home directory
# and can be told to fail, and `docker` there is a stand-in that prints what it is told.
# Everything it creates has a name of its own (flame_selftest_<pid>, flameselftest<pid>,
# selftest-<pid>) under /tmp, /sys/fs/cgroup/flamethrower, /run/systemd/system and one
# nftables table, and is removed by the code under test or, failing that, at exit.
#
#   agent_work/scripts/demo-cluster-selftest.sh      (as root; about 15 s; boots no VM)
#
# Cases (n1 repair; the finding each answers is Astra's review of chunk n1):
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
# Prints PASS and FAIL lines and SELFTEST: PASS or SELFTEST: FAIL; exit 0 or 1.
set -u
REPO=$(cd "$(dirname "$0")/../.." && pwd)
cd "$REPO" || exit 2
[ "$(id -u)" = 0 ] || { echo "demo-cluster-selftest: run as root"; exit 2; }
FAIL=0
ok() { echo "  PASS $*"; }
no() { echo "  FAIL $*"; FAIL=1; }
step() { echo "-- $*"; }
T=$(mktemp -d /tmp/flamethrower-cluster-selftest.XXXXXX)
ID=$$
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
export DEMO_STATE_ROOT=$T/state DEMO_AGENT_LOCK_DIR=$T/locks
mkdir -p "$DEMO_AGENT_LOCK_DIR"
CTL_SSH=fake@selftest W=/tmp SINCE=now VERSION=""
# shellcheck source=scripts/lib-install-demo.sh
. "$REPO/scripts/lib-install-demo.sh"
# shellcheck source=scripts/lib-cluster.sh
. "$REPO/scripts/lib-cluster.sh"
echo "== demo-cluster-selftest (scratch $T; the control host is a stand-in: nothing leaves this host)"

# make_state TAG: a state directory and the things it says a run made, all throwaway.
# Sets SDIR SFILE RW (the run's scratch) RCTL (its directory on the "control host").
make_state() {
  local tag=$1 i
  SDIR=$DEMO_STATE_ROOT/$tag SFILE=$DEMO_STATE_ROOT/$tag/state
  RW=$(mktemp -d "/tmp/flamethrower-demo-cluster.selftest-$ID-XXXXXX")
  RCTL=$FH/flamethrower-$tag
  mkdir -p "$SDIR/rel" "$T/opt" "$T/etc" "$T/var"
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
. "$REPO/scripts/lib-cluster.sh"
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
out=$("$REPO/scripts/demo-cluster-recover.sh" "$SDIR" 2>&1); rc=$?
[ $rc = 2 ] && grep -q "still running" <<<"$out" && nft list tables | grep -q "${NFT}_b" && ok "the recovery command refuses while the run's shell is alive (exit 2) and touches nothing" || no "recover against a live run: exit $rc: $out"
[ "$(readlink "/proc/$VPID/cwd")" = "$T" ] && kill -KILL "$VPID"; wait "$VPID" 2>/dev/null
nft list tables | grep -q "${NFT}_b" && [ -d "$CG-b-cli" ] && [ -f "$SFILE" ] && ok "after SIGKILL the shell's EXIT trap did not run: the table with its drop rule, the cgroup and the state file are still there" || no "the killed shell left nothing to recover (the test proves nothing)"
"$REPO/scripts/demo-cluster-recover.sh" | sed 's/^/  | /'
out=$("$REPO/scripts/demo-cluster-recover.sh" "$SDIR" 2>&1); rc=$?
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

step "after: nothing of the selftest on this host"
left=""
nft list tables | grep -q "flame_selftest_$ID" && left="$left nft-table"
for p in "/sys/fs/cgroup/$SLICE.slice" "$CG-cli" "$CG-b-cli" "$CG-u" "/run/systemd/system/flame-selftest-$ID-a.service.d" "$DEMO_STATE_ROOT/A" "$DEMO_STATE_ROOT/B"; do [ -e "$p" ] && left="$left $p"; done
[ -z "$left" ] && ok "no nftables table, slice, cgroup, drop-in or state directory of the selftest (nft list tables: $(nft list tables | wc -l) tables, none of this test's)" || no "left:$left"
[ $FAIL = 0 ] && echo "SELFTEST: PASS" || echo "SELFTEST: FAIL"
exit $FAIL
