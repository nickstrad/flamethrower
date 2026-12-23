# Adversarial findings live only on an unmerged branch

Reporter: Sonnet 5.6, strengthen step 5, 2026-12-23.

**What happened.** Plans, briefs and reviews cite `SOL-1` by name, but
`agent_work/adversarial/FINDINGS-sol.md` exists only on `sol/adversarial` (and its
evidence with it). From `main` or a branch off it, the finding is not there; finding it
took a search of the run directory and `git show origin/sol/adversarial:...`.

**Cost.** A few minutes now; more for an agent without the run directory.

**What would fix it.** Land the findings files (not the fixtures) on `main`, or file each
verified finding under `agent_work/questions/` when the lane closes. SOL-1 now has
`agent_work/questions/2026-12-23-slice4-left-down-cleanup.md`.
