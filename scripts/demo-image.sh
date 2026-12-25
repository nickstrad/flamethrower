#!/usr/bin/env bash
# demo-image.sh — images a user can make (PLAN.md 13.4, N4): `flame image build` and
# `flame image ls`.
#
# Builds three images and pushes them: from a directory (the pinned Alpine minirootfs,
# unpacked), from a `docker export` tar and from a `docker save` archive (both of
# curlimages/curl, which must already be on this host: nothing is pulled; without it those
# legs are PENDING). The save archive is also written with --out and booted once with
# --verify. Then one job per image on a real VM, each using the image's own tool. Oracle:
# each job's output digest equals the fixture (`flame debug audit --expect`); `flame image
# ls` shows the three tags, once each, with the digests `flame image get` and the push
# returned, also when paged one tag at a time and when filtered by name; three hostile
# archives (a path escaping the root, a device node, a link out of the tree) are each
# refused with nothing written: no output directory, no tag, an empty scratch directory
# and no file where the escape pointed. Negative legs show the checks can fail.
# Leaves nothing behind: the work directory, bucket prefix, schema and the exported
# container are removed. Prints VERDICT: PASS / FAIL / PENDING (<leg>).
set -u
. "$(dirname "$0")/lib-demo.sh"
cd "$REPO"
demo_init demo-image
FAIL=0
PENDING=""
DOCKER_IMAGE=${DEMO_IMAGE_DOCKER:-curlimages/curl:latest}
echo "== demo-image: flame image build and flame image ls (schema/prefix $RUNID)"
docker compose up -d --wait >/dev/null 2>&1 || { echo "  FAIL compose up"; verdict 1; exit 1; }
# compose up may have just recreated the shared store (another worktree's mount): wait
# until S3 answers, then give flamed a second chance if its 10 s health wait runs out.
for _ in $(seq 1 120); do curl -s -o /dev/null "$FLAME_S3_ENDPOINT" && break; sleep 0.5; done
bin/flamed migrate >/dev/null || { echo "  FAIL migrate"; verdict 1; exit 1; }
start_flamed || { stop_proc flamed; sleep 5; start_flamed; } || { verdict 1; exit 1; }
start_agent a1 --vcpus 2 --mem-mib 1024
SCRATCH=$W/scratch; mkdir -p "$SCRATCH"
CID=""
cleanup_container() { [ -n "$CID" ] && docker rm "$CID" >/dev/null 2>&1; CID=""; }
trap 'cleanup_container; demo_cleanup' EXIT

# ---- inputs ----
# shellcheck disable=SC1091
. images/pins.env
ALP=${FLAME_IMAGE_CACHE:-/var/tmp/flamethrower-image-cache}/alpine-minirootfs-$ALPINE_VERSION-x86_64.tar.gz
mkdir -p "$W/rootdir"
if echo "$ALPINE_SHA256_X86_64  $ALP" | sha256sum -c --quiet - 2>/dev/null && tar -xzf "$ALP" -C "$W/rootdir"; then
  echo "  input dir:         $W/rootdir (Alpine $ALPINE_VERSION minirootfs, unpacked)"
else
  echo "  FAIL the pinned Alpine minirootfs is not in the image cache (make images)"; FAIL=1
fi
HAVE_DOCKER=0
if docker image inspect "$DOCKER_IMAGE" >/dev/null 2>&1; then
  HAVE_DOCKER=1
  CID=$(docker create "$DOCKER_IMAGE" 2>/dev/null) && docker export -o "$W/export.tar" "$CID" && cleanup_container \
    || { echo "  FAIL docker export"; FAIL=1; }
  docker save "$DOCKER_IMAGE" -o "$W/save.tar" || { echo "  FAIL docker save"; FAIL=1; }
  echo "  input docker-export: $W/export.tar ($(du -h "$W/export.tar" | cut -f1), $DOCKER_IMAGE, container created, never started)"
  echo "  input docker-save:   $W/save.tar ($(du -h "$W/save.tar" | cut -f1))"
else
  PENDING="docker legs: $DOCKER_IMAGE is not on this host and the demo pulls nothing"
  echo "  PENDING: $PENDING"
fi

# ---- build and push ----
declare -A DIGEST
build() { # TAG SOURCE [extra flags]
  local tag=$1 src=$2 out; shift 2
  out=$($FLAME image build "$src" --push "$tag" --scratch "$SCRATCH" --json "$@" 2>"$W/logs/build-$tag.log")
  if [ $? != 0 ]; then echo "  FAIL build $tag:"; tail -3 "$W/logs/build-$tag.log" | sed 's/^/    /'; FAIL=1; return; fi
  DIGEST[$tag]=$(jq -r .digest <<<"$out")
  printf '  built %-15s %-11s %4s MiB %5s entries  manifest %s\n' "$tag" "$(jq -r .kind <<<"$out")" \
    "$(( $(jq -r .size <<<"$out") >> 20 ))" "$(jq -r .entries <<<"$out")" "${DIGEST[$tag]}"
  [ -n "$(jq -r '.verify // empty' <<<"$out")" ] && echo "    verify: $(jq -r .verify <<<"$out")"
}
echo "-- flame image build --push:"
build demo-dir:v1 "$W/rootdir"
if [ $HAVE_DOCKER = 1 ]; then
  build demo-export:v1 "$W/export.tar"
  build demo-save:v1 "$W/save.tar" --out "$W/img-save" --verify --verify-cmd curl --verify-cmd --version
  if [ -f "$W/img-save/image.json" ] && [ -f "$W/img-save/rootfs.ext4" ] && [ -f "$W/img-save/vmlinux" ]; then
    echo "    --out wrote image.json, rootfs.ext4, vmlinux (the directory run-local and image push take)"
  else echo "  FAIL --out did not leave an image directory"; FAIL=1; fi
fi
if [ -n "$(ls -A "$SCRATCH")" ]; then echo "  FAIL the scratch directory is not empty after the builds"; FAIL=1; fi

# ---- one job per image ----
printf 'flamethrower image demo\n' > "$W/data"
DSUM=$(sha256sum < "$W/data" | cut -d' ' -f1)
declare -A SUB
sub() { # NAME SHA ARGS...
  local name=$1 sha=$2 id; shift 2
  id=$($FLAME job submit --json "$@" 2>"$W/logs/submit-$name.log" | jq -r .job_id)
  [ -n "$id" ] && [ "$id" != null ] || { echo "  FAIL submit $name: $(tail -1 "$W/logs/submit-$name.log")"; FAIL=1; return; }
  SUB[$name]=$id; echo "$id SUCCEEDED $sha" >> "$W/expect"
  printf '  submitted %-8s %s\n' "$name" "$id"
}
echo "-- one job per image (on a real VM):"
[ -n "${DIGEST[demo-dir:v1]:-}" ] && sub dir "$(tree_sha release "$ALPINE_VERSION" sum "$DSUM  in/data")" \
  --image demo-dir:v1 --input data="$W/data" -- sh -c 'cat /etc/alpine-release > out/release; sha256sum in/data > out/sum'
# curl copies the input through a file:// URL: the output exists only if curl ran.
[ -n "${DIGEST[demo-export:v1]:-}" ] && sub export "$(tree_sha copy 'flamethrower image demo')" \
  --image demo-export:v1 --input data="$W/data" -- curl -sS file:///work/in/data -o /work/out/copy
[ -n "${DIGEST[demo-save:v1]:-}" ] && sub save "$(tree_sha via-curl 'flamethrower image demo')" \
  --image demo-save:v1 --input data="$W/data" -- curl -sS file:///work/in/data -o /work/out/via-curl
for n in dir export save; do
  [ -n "${SUB[$n]:-}" ] || continue
  timeout 300 $FLAME job wait "${SUB[$n]}" >/dev/null 2>&1
  printf '  %-8s %s\n' "$n" "$($FLAME job result "${SUB[$n]}" 2>&1 | head -1)"
done
if [ -s "$W/expect" ]; then
  echo "-- oracle 1 (flame debug audit --expect: each output digest equals its fixture):"
  $FLAME debug audit --expect "$W/expect" | sed 's/^/  /'; [ "${PIPESTATUS[0]}" = 0 ] || FAIL=1
  ZERO=sha256:$(printf '0%.0s' $(seq 1 64))
  awk -v z="$ZERO" 'NR==1{$3=z} {print}' "$W/expect" > "$W/expect-wrong"
  expect_fail "a fixture digest the job did not produce" "output digest differs" $FLAME debug audit --expect "$W/expect-wrong"
fi

# ---- image ls ----
echo "-- flame image ls:"
$FLAME image ls | sed 's/^/  /'
TAGS=$(for t in "${!DIGEST[@]}"; do echo "$t"; done | sort)
# ls_matches JSON_LINES: every built tag appears exactly once with the digest the push and
# `image get` returned, and nothing else is listed.
ls_matches() {
  local listed=$1 t g l ok=0
  [ "$(cut -d' ' -f1 <<<"$listed" | sort)" = "$TAGS" ] || { echo "  listed tags: $(cut -d' ' -f1 <<<"$listed" | tr '\n' ' ') want: $(tr '\n' ' ' <<<"$TAGS")"; ok=1; }
  for t in $TAGS; do
    g=$($FLAME image get "$t" | jq -r .digest)
    l=$(grep "^$t " <<<"$listed" | cut -d' ' -f2)
    [ "$l" = "$g" ] && [ "$g" = "${DIGEST[$t]}" ] || { echo "  $t: listed '$l', get $g, push ${DIGEST[$t]}"; ok=1; }
  done
  return $ok
}
ALL=$($FLAME image ls --json | jq -r '.images[] | "\(.name):\(.tag) \(.digest)"')
echo "-- oracle 2 (image ls: the tags, once each, with the digests image get and the push returned):"
if ls_matches "$ALL"; then echo "  PASS one page: $(wc -l <<<"$ALL") tags"; else FAIL=1; fi
PAGED=""; AFTER=""; PAGES=0
while :; do
  P=$($FLAME image ls --json --limit 1 ${AFTER:+--after "$AFTER"}) || { FAIL=1; break; }
  PAGED+="$(jq -r '.images[] | "\(.name):\(.tag) \(.digest)"' <<<"$P")"$'\n'; PAGES=$((PAGES + 1))
  AFTER=$(jq -r '.next // empty' <<<"$P"); [ -n "$AFTER" ] && [ $PAGES -lt 10 ] || break
done
PAGED=$(sed '/^$/d' <<<"$PAGED")
if ls_matches "$PAGED"; then echo "  PASS paged one tag at a time: $PAGES pages"; else FAIL=1; fi
if [ $HAVE_DOCKER = 1 ]; then
  ONE=$($FLAME image ls demo-save --json | jq -r '.images[] | "\(.name):\(.tag)"')
  [ "$ONE" = "demo-save:v1" ] && echo "  PASS filtered by name: $ONE" || { echo "  FAIL image ls demo-save listed: $ONE"; FAIL=1; }
fi
ls_matches "$(sed '1s/sha256:[0-9a-f]*/sha256:'"$(printf 'f%.0s' $(seq 1 64))"'/' <<<"$ALL")" >/dev/null \
  && neg_bad "a listed digest that differs from image get was accepted" || neg_ok "a listed digest that differs from image get is caught"
ls_matches "$(sed '1d' <<<"$ALL")" >/dev/null \
  && neg_bad "a listing missing a tag was accepted" || neg_ok "a listing missing a tag is caught"

# ---- hostile archives ----
echo "-- oracle 3 (hostile archives are refused with nothing written):"
python3 - "$W/hostile" <<'PY'
import io, os, sys, tarfile
d = sys.argv[1]; os.makedirs(d)
def arch(name, members):
    with tarfile.open(os.path.join(d, name), "w", format=tarfile.PAX_FORMAT) as t:
        for ti, data in members:
            t.addfile(ti, io.BytesIO(data) if data is not None else None)
def reg(n, data=b"x"):
    ti = tarfile.TarInfo(n); ti.size = len(data); ti.mode = 0o644; return ti, data
def dev(n):
    ti = tarfile.TarInfo(n); ti.type = tarfile.CHRTYPE; ti.devmajor, ti.devminor = 1, 1; return ti, None
def sym(n, target):
    ti = tarfile.TarInfo(n); ti.type = tarfile.SYMTYPE; ti.linkname = target; return ti, None
arch("escape.tar", [reg("bin/ok"), reg("../../../escaped-by-demo-image")])
arch("device.tar", [reg("bin/ok"), dev("dev/mem")])
arch("link-out.tar", [reg("bin/ok"), sym("etc/out", "../../../../etc/shadow")])
PY
hostile() { # NAME PATTERN
  local name=$1 pat=$2 out="$W/hostile-out-$1" tag="demo-hostile:$1"
  expect_fail "$name archive refused" "$pat" $FLAME image build "$W/hostile/$name.tar" --out "$out" --push "$tag" --scratch "$SCRATCH"
  [ ! -e "$out" ] && neg_ok "$name: no output directory" || neg_bad "$name: $out was written"
  $FLAME image get "$tag" >/dev/null 2>&1 && neg_bad "$name: tag $tag exists" || neg_ok "$name: no tag pushed"
  [ -z "$(ls -A "$SCRATCH")" ] && neg_ok "$name: scratch directory empty" || neg_bad "$name: scratch left $(ls "$SCRATCH")"
}
hostile escape 'refused: name "\.\./\.\./\.\./escaped-by-demo-image" escapes the root'
hostile device 'refused: "dev/mem" is a character device'
hostile link-out 'refused: link "etc/out" -> "\.\./\.\./\.\./\.\./etc/shadow" points out of the tree'
ESC=$(find "$W" /tmp -maxdepth 4 -name escaped-by-demo-image 2>/dev/null | head -1)
[ -z "$ESC" ] && neg_ok "no file named escaped-by-demo-image under $W or /tmp" || neg_bad "escape target written: $ESC"
# The "nothing written" checks can fail: plant an output directory and a scratch file.
mkdir -p "$W/hostile-out-plant"; [ ! -e "$W/hostile-out-plant" ] && neg_bad "a planted output directory was not seen" || neg_ok "a planted output directory is seen"
rmdir "$W/hostile-out-plant"
touch "$SCRATCH/plant"; [ -z "$(ls -A "$SCRATCH")" ] && neg_bad "a planted scratch file was not seen" || neg_ok "a planted scratch file is seen"
rm -f "$SCRATCH/plant"
expect_fail "the device archive also refused by the API-free path (--out only)" "character device" \
  $FLAME image build "$W/hostile/device.tar" --out "$W/hostile-out-device2" --scratch "$SCRATCH"
echo "  with --drop-special the device node is dropped and named instead:"
$FLAME image build "$W/hostile/device.tar" --out "$W/dropped" --drop-special --scratch "$SCRATCH" 2>&1 | grep -E 'dropped' | sed 's/^/    /'
rm -rf "$W/dropped"

if [ -n "$PENDING" ] && [ $FAIL = 0 ]; then echo "VERDICT: PENDING ($PENDING)"; exit 0; fi
verdict $FAIL
exit $FAIL
