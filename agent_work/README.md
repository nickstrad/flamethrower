# agent_work/ — the agents' workbench (mandatory; see AGENTS.md section 0)

This folder is where the agents who build Flamethrower leave what they learned, built and
tripped over, so the next agent does not rediscover it. It follows the pattern of
`distributed-systems-algorithms/agent_work`. It is not part of the product: no product
package imports anything here, and the product builds and runs without it.

## Layout

| Path | Holds |
|---|---|
| `worklog/` | One file per unit of work: what was done and what it added to this folder. Required every time. |
| `pain-points/` | Friction agents actually hit, one file each. Written when it happens. |
| `scripts/` | Reusable scripts, probes and harness drivers, indexed in `scripts/README.md`. |
| `kb/` | Working knowledge about this codebase: how parts fit, gotchas, tool quirks. |
| `questions/` | Open questions, marked `owner`, `planner` or `agent`. Answered ones move to `questions/answered/`. |
| `side-quests/` | Small, bounded research tasks sized for a quick model. |
| `COORDINATION.md` | Who is working on what right now, when more than one agent is active. |

## Rules

1. **Attribute everything.** Every entry carries the seat or model that wrote it and the
   UTC date. Unattributed entries are treated as unverified.
2. **Write it when it happens.** A pain point, a useful script or a non-obvious fact goes in
   during the session that produced it.
3. **Every unit of work leaves a work log** that states its pain points and scripts, or
   says `none` with a reason. `scripts/check-agent-work.sh` checks this.
4. **kb entries cite evidence**: file paths, symbols, commands with their output, or commit
   SHAs. When the code changes under an entry, update it in the same change or mark it
   stale with a date.
5. **Scripts must run.** Each has an index line saying what it does, how to run it, and
   what it showed the last time it ran, with who and when. Broken scripts are fixed or
   deleted, never left.
6. **Pain points get closed.** When one is fixed, add a `Resolved:` line with the commit
   and move the file to `pain-points/resolved/`. Do not delete it.
7. **Questions say what would settle them** and who can. Answered questions keep the answer
   and its source.
8. **No secrets**, no credentials, no tokens, anywhere in this folder.
9. **This folder never becomes a dependency.** Go code here, if any, lives in its own
   module under `scripts/`.
