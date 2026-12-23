# A mutation run plants code in the same tree other test runs use

Reporter: Opus 5.5, strengthen (steps 2/4/6), 2026-12-23.
Area: tooling | process

What happened: `agent_work/scripts/model-mutations.sh` edits `internal/control/service.go`
(or a test file) in place for each mutation and restores it afterwards. I started a
reliability loop of `go test ./internal/control/` in the background while it ran. The
loop compiled the mutated `service.go`, so two of its runs were failures of the planted
mutation, not results about the code. Editing a test file during a mutation run has the
same problem: the restore overwrites the edit.
Cost: about 10 minutes, and a discarded measurement.
Workaround: wait for the script's completion marker before running or editing anything
under `internal/control/`; `git diff --stat internal/control/service.go` shows whether a
mutation is still planted.
Fix wanted: `model-mutations.sh --tree` with a throwaway `git worktree` by default, so a
mutation never touches the working checkout.

Again (Opus 5.5, strengthening repair round, 2026-12-23): the five agent mutations with
`--repeat 3` took about 25 minutes in the main checkout, and nothing touching
`internal/agent` could be built or tested meanwhile, so verification of the other fixes
waited for it. `--tree` with a scratch worktree is the workaround; the default is still
the working checkout.
