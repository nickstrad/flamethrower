#!/usr/bin/env bash
# ux-walkthrough.sh — runs every example in docs/ux-work-guide.md against a throwaway cluster
# (one flamed, one agent, own Postgres schema and bucket prefix via scripts/lib-demo.sh,
# deleted on exit) and prints the real CLI output. Needs root, `make deps-up build images`.
# Takes one VM slot. Not a pass/fail harness: read the output.
set -u
. "$(cd "$(dirname "$0")/../.." && pwd)/scripts/lib-demo.sh"
cd "$REPO"
demo_init uxdoc
F=$FLAME
x() { echo; echo "\$ ${*}"; "$@"; echo "[exit $?]"; }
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
x $F job wait "$J1"
x $F job get "$J1"
x $F job result "$J1"
x $F job result "$J1" --extract "$W/out1"; find "$W/out1" -type f -exec sh -c 'echo "  {}:"; cat {}' \;
x $F job result --json "$J1"
x $F job history "$J1"
x $F job logs "$J1"
echo "== resubmit same id, same request"
x $F job submit --id "$J1" --image demo:v1 --input a="$W/a.txt" -- sh -c 'sha256sum in/a > out/sum.txt'
echo "== same id, different request"
x $F job submit --id "$J1" --image demo:v1 -- true
echo "== --json submit"
x $F job submit --json --image demo:v1 --env GREETING=hi -- sh -c 'echo $GREETING > out/g.txt'
echo "== failing job"
J2=$($F job submit --image demo:v1 --max-attempts 2 -- sh -c 'echo failing on purpose; exit 7')
x $F job wait "$J2"
x $F job get "$J2"
x $F job result "$J2"
x $F job result "$J2" --extract "$W/out2"
x $F job logs "$J2"
x $F job history "$J2"
echo "== timeout job"
J3=$($F job submit --image demo:v1 --timeout 3 --max-attempts 1 -- sh -c 'echo start; sleep 60')
x $F job wait "$J3"
x $F job get "$J3"
echo "== validation"
head -c $((70<<20)) /dev/zero > "$W/big.bin"
x $F job submit --image demo:v1 --input big="$W/big.bin" -- true
x $F job submit --image nosuch:v1 -- true
x $F job submit --image demo:v1 --scratch-mib 512 -- true
x $F job submit --image demo:v1 --arch arm64 -- true
x $F job submit --image demo:v1
echo "== too big for any node"
J4=$($F job submit --image demo:v1 --vcpus 8 --mem-mib 512 -- true)
sleep 4
x $F job get "$J4"
x $F job logs "$J4"
x $F job result "$J4"
x $F job cancel "$J4"
echo "== live job, top, logs -f, cancel"
J5=$($F job submit --image demo:v1 -- sh -c 'i=0; while [ $i -lt 30 ]; do echo tick $i; i=$((i+1)); sleep 1; done')
sleep 8
x $F top --once
x $F job get "$J5"
echo; echo "\$ timeout 6 flame job logs -f $J5"; timeout 6 $F job logs -f "$J5"; echo "[exit $?]"
x $F job cancel "$J5"
sleep 3
x $F job get "$J5"
x $F job result "$J5"
x $F job cancel "$J1"
x $F job ls
x $F top --once
echo "== drain"
NID=$($F node ls --json | jq -r '.[0].node_id // .nodes[0].node_id')
J6=$($F job submit --image demo:v1 -- sh -c 'sleep 20; echo done > out/d.txt')
sleep 6
x $F node drain "$NID"
x $F job wait "$J6"
x $F job get "$J6"
x $F node ls
x $F gc
