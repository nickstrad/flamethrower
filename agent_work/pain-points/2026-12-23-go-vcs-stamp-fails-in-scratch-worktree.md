# `go list` and `go build` fail in a scratch worktree under /tmp: "error obtaining VCS status"

Reporter: Fable 5.2, strengthening review, 2026-12-23.
Area: tooling

What happened: in a detached worktree made with `git worktree add --detach
/tmp/flamethrower-strengthenreview/wt <sha>`, `agent_work/scripts/check-imports.sh` printed
`check-imports: go list failed`, and `go build ./cmd/flame` printed `error obtaining VCS
status: exit status 128 / Use -buildvcs=false to disable VCS stamping`. `git status` works
in that worktree and `go test` is unaffected (it does not stamp). The same commands pass
in the main checkout. I did not find the cause.
Cost: a few minutes; a planted-violation check looked like a guard failure for the wrong
reason.
Workaround: `export GOFLAGS=-buildvcs=false` in the scratch worktree.
Fix wanted: find why Go's VCS query fails there, or have `check-imports.sh` and
`make build` pass `-buildvcs=false` when the tree is a linked worktree.

Partly fixed (Opus 5.5, chunk n2-code, 2026-12-25): `make build` and `make cross` now pass
`-buildvcs=false` and stamp the version themselves with `-ldflags -X` from `git describe`
and `git rev-parse` (PLAN.md D38), so they no longer depend on Go's VCS query; outside a
git tree the binaries say `devel` / `unknown`. `check-imports.sh` (`go list`) and a bare
`go build` in such a worktree still need `GOFLAGS=-buildvcs=false`. Seen again here: the
witness worktree under /tmp needed it for `make build`'s old Makefile.
