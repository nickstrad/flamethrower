# Moving a pain point to resolved/ fails the gate on work logs that name it

Reporter: Opus 5.5, chunk n2-install, 2026-12-25 UTC.
Area: tooling | process

What happened: n2-install moved `2026-12-23-shared-seaweedfs-recreated-mid-test.md` to
`resolved/`, as the pain-point README says. `check-agent-work.sh main` checks every work
log the branch adds relative to main, and that includes the unmerged n2-code work log this
branch is based on, which named the old path: "GATE FAIL: check-agent-work … names
agent_work/pain-points/2026-12-23-shared-seaweedfs-recreated-mid-test.md, which does not
exist". Every other step of the gate had passed (VERDICT: PASS), so the whole 20-minute
gate, plus its wait for the lock, ran again.
Cost: one gate run (about 40 minutes with the lock wait).
Workaround: after moving a pain point, `grep -rn "pain-points/<name>" agent_work docs`
and update the paths (n2-install edited the n2-code work log's reference), then run
`agent_work/scripts/check-agent-work.sh main` before the gate. Any other unmerged branch
whose work log names the old path will hit the same failure after this lands.
Fix wanted: have `check-agent-work.sh` accept a path that exists under `resolved/`, or
check only the work log the change adds rather than every one inherited from an unmerged
base.
