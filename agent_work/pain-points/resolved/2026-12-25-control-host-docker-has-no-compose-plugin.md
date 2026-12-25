# The control host's Docker has no Compose plugin, and its user cannot add one

Reporter: Fable 5.2, chunk n1, 2026-12-25 UTC.
Area: environment | installer

What happened: nickstradlab runs Ubuntu's `docker.io` 29.1.3, which ships no Compose
plugin: `docker compose version` prints `docker: unknown command: docker compose`.
`install-control.sh` (as n2-install built it) required `docker compose` and died with
"docker compose (v2) is not available" before installing anything; the user there has no
root, so `apt install docker-compose-v2` was not an option. vm-1 has the plugin (Docker's
own apt repository), which is why `make demo-install` never saw this.
Evidence: `/root/runs/flamethrower-completeness-build-2026-12-25/n1-evidence/witness-compose-before.log`
(the installer at 5ca19af run on the lab: exit 1, nothing installed).
Cost: the first builder's first half hour, and the design of a flag.
Workaround: the Compose plugin is one static binary. Copy
`/usr/libexec/docker/cli-plugins/docker-compose` from a host that has it (or download it
from the docker/compose releases) and run it by path.
Resolved: eeaa6a4 (`install-control.sh --compose-bin FILE` installs the binary beside
`flame-stack`, which uses it when present; `scripts/demo-cluster.sh` copies vm-1's when
the control host has none). Runbook: "Install a control plane".
