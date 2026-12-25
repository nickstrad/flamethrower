#!/usr/bin/env bash
# build-release.sh — assemble a release directory and its tarball (make release; PLAN.md
# D35, D39). Everything a person needs to install a control plane or a node, and nothing
# that needs a checkout:
#
#   dist/flamethrower-<version>-linux-amd64/
#     VERSION, SHA256SUMS, pins.env
#     bin/          flame, flamed, flame-agent, flame-init (static, version-stamped), flame-stack
#     compose/      compose.yaml (the production stores)
#     deploy/systemd/  flame-agent.service, agent.env.example, flamed.service,
#                   flamed-stack.service, control.env.example, user/{flamed,flamed-stack}.service
#     images/x86_64/   rootfs.ext4, image.json (the kernel is downloaded by install-node.sh)
#     install-node.sh, install-control.sh, install-lib.sh
#     docs/runbook.md
#   dist/flamethrower-<version>-linux-amd64.tar.gz
#
# Env: VERSION, COMMIT (default: git describe / git rev-parse, as make build stamps),
# DIST (default dist). Needs images/out/x86_64 (make images).
set -euo pipefail
cd "$(dirname "$0")/.."
VERSION=${VERSION:-$(git describe --tags --always --dirty 2>/dev/null || echo devel)}
COMMIT=${COMMIT:-$(git rev-parse HEAD 2>/dev/null || echo unknown)}
DIST=${DIST:-dist}
NAME=flamethrower-$VERSION-linux-amd64
OUT=$DIST/$NAME
IMG=images/out/x86_64
if [ ! -f "$IMG/rootfs.ext4" ] || [ ! -f "$IMG/image.json" ]; then echo "build-release: no guest image in $IMG (make images)" >&2; exit 1; fi
rm -rf "$OUT" "$DIST/$NAME.tar.gz"
mkdir -p "$OUT/bin" "$OUT/compose" "$OUT/deploy/systemd/user" "$OUT/images/x86_64" "$OUT/docs"
pkg=github.com/nickstrad/flamethrower/internal/version
for c in flame flamed flame-agent flame-init; do
  CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -buildvcs=false \
    -ldflags "-s -w -X $pkg.version=$VERSION -X $pkg.commit=$COMMIT" -o "$OUT/bin/$c" "./cmd/$c"
done
install -m 0755 deploy/install/flame-stack "$OUT/bin/flame-stack"
install -m 0755 deploy/install/install-node.sh deploy/install/install-control.sh "$OUT/"
install -m 0644 deploy/install/install-lib.sh "$OUT/"
install -m 0644 deploy/compose/compose.yaml "$OUT/compose/"
install -m 0644 deploy/systemd/flame-agent.service deploy/systemd/agent.env.example \
  deploy/systemd/flamed.service deploy/systemd/flamed-stack.service deploy/systemd/control.env.example "$OUT/deploy/systemd/"
install -m 0644 deploy/systemd/user/flamed.service deploy/systemd/user/flamed-stack.service "$OUT/deploy/systemd/user/"
install -m 0644 images/pins.env "$OUT/pins.env"
cp --sparse=always "$IMG/rootfs.ext4" "$OUT/images/x86_64/rootfs.ext4"
install -m 0644 "$IMG/image.json" "$OUT/images/x86_64/"
install -m 0644 docs/runbook.md "$OUT/docs/"
echo "$VERSION" > "$OUT/VERSION"
(cd "$OUT" && find . -type f | sed 's|^\./||' | sort | xargs sha256sum > "../$NAME.sums" && mv "../$NAME.sums" SHA256SUMS)
tar -C "$DIST" --sparse -czf "$DIST/$NAME.tar.gz" "$NAME"
echo "release: $OUT ($(du -sh --apparent-size "$OUT" | cut -f1) apparent), $DIST/$NAME.tar.gz ($(du -h "$DIST/$NAME.tar.gz" | cut -f1))"
"$OUT/bin/flamed" --version
