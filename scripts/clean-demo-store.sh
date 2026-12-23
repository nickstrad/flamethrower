#!/usr/bin/env bash
# clean-demo-store.sh — empty the development object store's demo bucket, or one demo
# run's prefix in it, and reclaim the space (Fable review finding 7).
#
# Usage:
#   scripts/clean-demo-store.sh                 delete every object in the demo bucket
#   scripts/clean-demo-store.sh --prefix RUNID  delete one run's prefix (demo_cleanup does this)
#   scripts/clean-demo-store.sh --status        print volume use and the bucket's size only
# Env: FLAME_S3_BUCKET (default flamethrower-demo). Never touches another bucket.
#
# Why: SeaweedFS in compose.yaml has 100 volumes of 64 MB. Every demo pushes the image
# (~110 MB) under its own prefix; without cleanup the store fills and answers HTTP 500
# "no writable volumes" to any sizeable upload. Deleting marks space as garbage; a vacuum
# compacts the volumes so they take writes again; deleting the whole bucket frees its
# volumes outright.
#
# It works through `weed shell` inside this repository's seaweedfs service
# (docker compose exec), so it needs no S3 client. It refuses to empty the whole bucket
# while a demo run recorded under /tmp/flamethrower-demo-s*/pids is alive.
set -u
REPO=$(cd "$(dirname "$0")/.." && pwd)
BUCKET=${FLAME_S3_BUCKET:-flamethrower-demo}
MODE=all PREFIX=
case "${1:-}" in
  "") ;;
  --prefix) [ -n "${2:-}" ] || { echo "usage: $0 [--prefix RUNID | --status]" >&2; exit 2; }; MODE=prefix PREFIX=$2 ;;
  --status) MODE=status ;;
  *) echo "usage: $0 [--prefix RUNID | --status]" >&2; exit 2 ;;
esac
case "$BUCKET$PREFIX" in *[!A-Za-z0-9._-]*) echo "refusing odd bucket or prefix name: $BUCKET $PREFIX" >&2; exit 2 ;; esac

wshell() { docker compose -f "$REPO/compose.yaml" exec -T seaweedfs weed shell 2>&1; }
status() {
  printf 'volume.list\nfs.du /buckets/%s\n' "$BUCKET" | wshell \
    | grep -E '^Topology|logical size' | sed -e 's/^Topology /  volumes: /' -e 's/^block/  bucket: block/'
}

if [ "$MODE" = status ]; then status; exit 0; fi
if [ "$MODE" = all ]; then
  for f in /tmp/flamethrower-demo-s*/pids/*; do
    [ -e "$f" ] || continue
    p=$(cat "$f" 2>/dev/null); [ -n "$p" ] && kill -0 "$p" 2>/dev/null || continue
    echo "refusing: a demo is running ($f, pid $p); wait for it or use --prefix" >&2; exit 1
  done
  echo "before:"; status
  # Deleting the bucket drops its collection, which frees its volumes at once; the next
  # flamed start creates the bucket again (flamed serve creates it if absent).
  target=/buckets/$BUCKET
  cmd="s3.bucket.delete -name $BUCKET"
else
  target=/buckets/$BUCKET/$PREFIX
  # fs.rm on a missing path is not worth failing on (the run may have written nothing).
  cmd="fs.rm -r $target"
fi
# The vacuum compacts volumes holding deleted data so they take writes again; the
# threshold is SeaweedFS's own periodic-vacuum default.
out=$(printf 'lock\n%s\nvolume.vacuum -garbageThreshold 0.3\nunlock\n' "$cmd" | wshell)
rc=$?
# An already-absent bucket is already empty.
if [ $rc -ne 0 ] && [ "$MODE" = all ] && echo "$out" | grep -q 'bucket not found'; then rc=0; fi
echo "$out" | grep -iE 'error|failed' | grep -viE 'no such|not found' | head -5 >&2
[ $rc -eq 0 ] || { echo "weed shell failed ($rc)" >&2; exit 1; }
if [ "$MODE" = all ]; then echo "after:"; status; else echo "deleted $target"; fi
