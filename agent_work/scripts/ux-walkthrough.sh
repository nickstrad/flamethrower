#!/usr/bin/env bash
# ux-walkthrough.sh — runs every example in docs/ux-work-guide.md against a throwaway cluster
# (one flamed, one agent, own Postgres schema and bucket prefix via scripts/lib-demo.sh,
# deleted on exit) and prints the real CLI output. Needs root, `make deps-up build images`.
# Takes one VM slot. Since N6 it also checks what a script relies on: every command whose
# exit status the guide states is run through `xc CODE ...`, which prints `PASS`/`FAIL
# exit-code` lines, and the run ends in `VERDICT: PASS` or `VERDICT: FAIL`. The rest of the
# output is for reading against the guide. Run the gate lock around it when other
# worktrees may be running demos (AGENTS.md section 4).
set -u
. "$(cd "$(dirname "$0")/../.." && pwd)/scripts/lib-demo.sh"
cd "$REPO"
demo_init uxdoc
F=$FLAME
FAIL=0
x() { echo; echo "\$ ${*}"; "$@"; echo "[exit $?]"; }
# xc WANT CMD...: run CMD like x, and require exit status WANT.
xc() {
  local want=$1 rc; shift
  echo; echo "\$ ${*}"; "$@"; rc=$?; echo "[exit $rc]"
  if [ "$rc" = "$want" ]; then echo "  PASS exit-code $want: $*"; else echo "  FAIL exit-code: want $want, got $rc: $*"; FAIL=1; fi
}
# check DESC CMD...: CMD must succeed (a grep on captured output, typically).
check() { local d=$1; shift; if "$@"; then echo "  PASS $d"; else echo "  FAIL $d"; FAIL=1; fi; }
bin/flamed migrate >/dev/null && start_flamed || exit 1
start_agent a1 --vcpus 2 --mem-mib 1024
sleep 3
x $F node ls
x $F image push demo:v1 images/out/x86_64
x $F image get demo:v1
printf 'hello flamethrower\n' > "$W/a.txt"; head -c 300000 /dev/urandom > "$W/b.bin"
echo; echo '$ flame job submit --image demo:v1 --input a=a.txt -- sh -c "sha256sum in/a > out/sum.txt"'
J1=$($F job submit --image demo:v1 --input a="$W/a.txt" -- sh -c 'sha256sum in/a > out/sum.txt'); echo "[stdout: $J1]"
x $F job get "$J1"
x $F job logs "$J1"
xc 0 $F job wait "$J1"
x $F job get "$J1"
xc 0 $F job result "$J1"
xc 0 $F job result "$J1" --extract "$W/out1"; find "$W/out1" -type f -exec sh -c 'echo "  {}:"; cat {}' \;
xc 0 $F job result --json "$J1"
x $F job history "$J1"
x $F job logs "$J1"
echo "== resubmit same id, same request"
x $F job submit --id "$J1" --image demo:v1 --input a="$W/a.txt" -- sh -c 'sha256sum in/a > out/sum.txt'
echo "== same id, different request"
xc 1 $F job submit --id "$J1" --image demo:v1 -- true
echo "== --json submit"
x $F job submit --json --image demo:v1 --env GREETING=hi -- sh -c 'echo $GREETING > out/g.txt'
echo "== failing job (it leaves a partial output before exiting 7)"
J2=$($F job submit --image demo:v1 --max-attempts 2 -- sh -c 'echo failing on purpose; echo half > out/partial.txt; exit 7')
xc 5 $F job wait "$J2"
x $F job get "$J2"
xc 5 $F job result "$J2"
xc 5 $F job result "$J2" --extract "$W/out2"
xc 0 $F job logs "$J2"
x $F job history "$J2"
echo "== any attempt of the failed job (N6)"
xc 0 $F job logs "$J2" --attempt 1
xc 0 $F job result "$J2" --attempt 1
xc 0 $F job result "$J2" --attempt '#2' --extract "$W/out2-a2"; find "$W/out2-a2" -type f -exec sh -c 'echo "  {}:"; cat {}' \;
check "the failed attempt's partial output was extracted" grep -qx half "$W/out2-a2/partial.txt"
xc 0 $F job result --json "$J2" --attempt 1
echo "== a command that exits 0 but whose attempt fails (edge 24)"
J7=$($F job submit --image demo:v1 --max-attempts 1 --output-mib 1 -- sh -c 'head -c 2000000 /dev/zero > out/big; echo wrote too much')
OUT7=$($F job wait "$J7"); RC7=$?
echo; echo "\$ flame job wait $J7"; echo "$OUT7"; echo "[exit $RC7]"
check "the output_too_large job exits 5" test "$RC7" = 5
check "its line names the attempt reason and exit code" grep -q 'attempt_reason=output_too_large attempt_exit_code=0' <<<"$OUT7"
check "its line never says exit=" bash -c '! grep -q " exit=" <<<"$1"' _ "$OUT7"
echo "== timeout job"
J3=$($F job submit --image demo:v1 --timeout 3 --max-attempts 1 -- sh -c 'echo start; sleep 60')
xc 5 $F job wait "$J3"
x $F job get "$J3"
echo "== validation"
head -c $((70<<20)) /dev/zero > "$W/big.bin"
xc 1 $F job submit --image demo:v1 --input big="$W/big.bin" -- true
xc 1 $F job submit --image nosuch:v1 -- true
xc 1 $F job submit --image demo:v1 --scratch-mib 512 -- true
xc 2 $F job submit --image demo:v1
echo "== too big for any node"
J4=$($F job submit --image demo:v1 --vcpus 8 --mem-mib 512 -- true)
sleep 4
x $F job get "$J4"
xc 4 $F job logs "$J4"
xc 4 $F job result "$J4"
xc 4 $F job wait --timeout 2s "$J4"
xc 4 $F job submit --image demo:v1 --vcpus 8 --mem-mib 512 --wait --wait-timeout 2s -- true
xc 0 $F job cancel "$J4"
xc 3 $F job wait "$J4"
xc 3 $F job result "$J4"
echo "== live job, top, logs -f, cancel"
J5=$($F job submit --image demo:v1 -- sh -c 'i=0; while [ $i -lt 30 ]; do echo tick $i; i=$((i+1)); sleep 1; done')
sleep 8
x $F top --once
x $F job get "$J5"
xc 4 $F job result "$J5"
xc 0 $F job logs "$J5" --attempt 1
echo; echo "\$ timeout 6 flame job logs -f $J5"; timeout 6 $F job logs -f "$J5"; echo "[exit $?]"
xc 0 $F job cancel "$J5"
sleep 3
x $F job get "$J5"
xc 3 $F job result "$J5"
x $F job cancel "$J1"
x $F job ls
xc 0 $F job ls --state FAILED
LSF=$($F job ls --state FAILED)
check "job ls --state FAILED lists the failed jobs and no other" \
  bash -c 'grep -q "$2" <<<"$1" && grep -q "$3" <<<"$1" && ! grep -q "$4" <<<"$1"' _ "$LSF" "$J2" "$J3" "$J1"
x $F top --once
echo "== submit --wait"
xc 0 $F job submit --image demo:v1 --wait -- sh -c 'echo ok > out/ok.txt'
xc 5 $F job submit --image demo:v1 --max-attempts 1 --wait -- false
echo "== drain"
NAME=$($F node ls --json | jq -r '(.[0] // .nodes[0]).name')
NID=$($F node ls --json | jq -r '(.[0] // .nodes[0]).node_id')
J6=$($F job submit --image demo:v1 -- sh -c 'sleep 20; echo done > out/d.txt')
sleep 6
xc 1 $F node drain nobody-by-this-name
xc 0 $F node drain "${NID:0:8}"
xc 0 $F job wait "$J6"
x $F job get "$J6"
xc 0 $F node drain --wait --timeout 90s "$NAME"
x $F node ls
x $F gc
verdict $FAIL
