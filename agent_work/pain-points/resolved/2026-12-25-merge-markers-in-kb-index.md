# The kb index on main held unresolved merge-conflict markers

Reporter: Opus 5.5, chunk n5-agent, 2026-12-25.
Area: process

What happened: reading `agent_work/kb/README.md` at the start of the chunk (base
82296c3, local `main`), its index ended in `<<<<<<< HEAD` / `=======` /
`>>>>>>> completeness/ci` around the `diagrams.md` and `ci-runner-vs-vm1.md` lines: the
merge of `completeness/ci` after `completeness/c4` kept both sides with the markers.
Nothing checks markdown files for conflict markers, so the gate passed.
Cost: a minute; a reader could miss one of the two entries.
Workaround: kept both lines, removed the markers.
Fix wanted: `git diff --check` flags conflict markers only in the diff it is given; the
gate's `git diff --check <base>` would have caught it on the merge commit itself had the
merge been gated with its first parent as the base. A one-line `grep -rn '^<<<<<<< '`
over tracked files in `gate.sh` would catch it on any later base.

Resolved: chunk n5-agent (this branch) — both index lines kept, markers removed.
