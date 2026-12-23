# Overlay sources must be excluded from normal package discovery

Reporter: Sol · 2026-12-23.

Putting package-specific overlay test sources together under the seat directory as `.go` caused `go list ./...` (and the import control) to fail with mixed packages. Keep overlay sources as `.go.txt`; run.sh maps them onto synthetic `_test.go` paths in their intended package. No product file is edited, and the normal module remains discoverable.

Resolved: b3d6e47 — corrected fixture boundaries and source snapshots; the final sequential replay has no unexpected failures.
