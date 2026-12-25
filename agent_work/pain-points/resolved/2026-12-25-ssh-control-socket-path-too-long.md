# ssh ControlPath under a demo's scratch directory overruns the Unix socket limit

Reporter: Fable 5.2, chunk n1, 2026-12-25 UTC.
Area: tooling | harness

What happened: `scripts/lib-install-demo.sh` kept its ssh ControlMaster socket at
`$W/ctl-%C`. `%C` is 40 hex characters and ssh appends a 17-character suffix while it
connects; with `W=/tmp/flamethrower-demo-cluster-lab-agent.XXXXXX` the path is over the
107 bytes a Unix socket path may have. ssh then prints `unix_listener: path "..." too long
for Unix domain socket` and, with BatchMode, every `ctl` call returns nothing: the script
read an empty home directory and reported "cannot reach nick@... over ssh". With
`W=/tmp/flamethrower-demo-cluster.XXXXXX` the same code is 7 bytes under the limit and
works, so the bug depends on the demo's name.
Evidence: `/root/runs/flamethrower-completeness-build-2026-12-25/n1-evidence/demo-cluster-lab-agent-try1.log`.
Cost: ten minutes; it would have cost more had the short name not worked first.
Resolved: 804eea9 (the socket lives in its own `mktemp -d /tmp/flame-ctl.XXXXXX`, removed
by `ctl_close`).
