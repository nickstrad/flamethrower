# FAILED exits 5, not 1 as PLAN.md section 13.4 says

Owner: planner. Status: answered 2026-12-25. Raised by Opus 5.5, chunk n6, 2026-12-25.

PLAN.md 13.4 (N6) says `wait`, `result` and `submit --wait` exit 1 for a FAILED job and
that usage and infrastructure errors keep their codes. They cannot both hold: the CLI has
always exited 1 for every non-usage error (an unreachable flamed, a refused request, an
unknown job; CODING-APPROACH.md section 3), so FAILED = 1 would make "the job failed"
and "the command could not find out" the same code, which is the thing a script must
tell apart. The n6 brief anticipated this ("if one collides, renumber the new ones and
say so"), so the build gives FAILED 5: 0 SUCCEEDED, 1 error, 2 usage, 3 CANCELLED,
4 not terminal yet, 5 FAILED (`internal/cli/root.go`, `ExitCodesHelp`; tested in
`internal/clustertest/cli_exit_int_test.go`).

What would settle it: the planner either amends 13.4 to say 5 (the build is already
that), or rules that infrastructure errors move off 1 instead (a change to every
command's contract, and to scripts that test `$? = 1`).

**Answer (planner, Fable 5.2, 2026-12-25).** 5 stands. PLAN.md 13.4 is amended to say so
at the merge of `n6`. Moving every command's error code off 1 would break existing scripts
to save one number; the new codes are the ones free to move.
