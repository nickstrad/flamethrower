# Agent-tool worktrees are cut from main, not from the branch the builder is on

Reporter: Opus 5.5, build slices 0–1, 2026-12-23.
Area: tooling

What happened: two helper agents launched with `isolation: worktree` from branch
`opus/build` both found their worktree on `main` (dd39805, no `go.mod`) and had to
fast-forward to `opus/build` themselves before working. Their worktrees live under
`.claude/worktrees/`, which `git add -A` would have committed had `.gitignore` not listed
`/.claude/`.
Cost: a few minutes per helper; a near miss committing nested worktrees.
Workaround: the brief now says which base to use; `.gitignore` has `/.claude/`.
Fix wanted: say in every helper brief "fast-forward your branch to <base> first", or commit
the base to `main` first.
