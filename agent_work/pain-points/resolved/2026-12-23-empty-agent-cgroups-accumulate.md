# Empty `agent-<name>` cgroup directories pile up under `/sys/fs/cgroup/flamethrower`

Reporter: Fable 5.2, re-review of the repair round, 2026-12-23.
Area: harness / environment

What happened: after the re-review's demo runs, `/sys/fs/cgroup/flamethrower/` on vm-1 held
137 entries, nearly all `agent-demo_*` directories left by earlier demo runs. All were
empty (no PID in any `cgroup.procs`). An agent removes its attempt cgroups and never its
own root, and each demo run names its agents after its run ID, so every run leaves one
directory per agent until the next reboot.
Cost: none yet. It makes "is any VMM left?" checks slower to read, and a glob over
`agent-*` grows without bound on a long-lived host.
Fix (not done): have the agent remove its root cgroup on a clean exit, or have
`demo_cleanup` in `scripts/lib-demo.sh` `rmdir` the run's `agent-$RUNID-*` directories.
Until then: `rmdir` only directories whose `cgroup.procs` is empty and whose run is not in
`/tmp/flamethrower-demo-s*/pids`.

Resolved (Opus 5.5, follow-up batch, 2026-12-23): `demo_cleanup` in `scripts/lib-demo.sh`
now `rmdir`s the run's own `agent-$RUNID-*` roots (only empty ones: `rmdir` refuses
anything else). Roots left by runs before this change still need the manual rule above.
The promote-Sol helper (Opus 5.5) made the same fix independently in its worktree and
extended it to empty `attempt-*` children (`find -depth -exec rmdir`); that version is the
one kept. Its first run after the change left 0 cgroups, and it removed the 11 empty roots
its earlier runs had left.
