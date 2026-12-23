# The gate fails with "could not import … no such file" when the Go cache is cleaned under it

Reporter: Opus 5.5, build slice 8 final gate, 2026-12-23.
Area: environment

What happened: `agent_work/scripts/gate.sh main` failed at `make test-int` with
`could not import net/http (open /root/.cache/go-build/…-d: no such file or directory)`
for four packages. Nothing in the code had changed since a passing run. The shared
`~/.cache/go-build` had shrunk to 1.4 GB: another session on vm-1 had run the documented
disk-cleanup recipe (`go clean -cache`, machine kb entry vm-1-disk-audit-and-safe-cleanup)
while the gate was compiling.
Cost: ~10 minutes (one wasted gate run).
Workaround: re-run the gate. A gate could set `GOCACHE` to a private directory under its
scratch dir to be immune, at the cost of a cold build.
Status: open.
