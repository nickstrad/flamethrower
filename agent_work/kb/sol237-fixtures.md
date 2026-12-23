# Slice 2/3/7 campaign fixture notes

Sol/Codex, 2026-12-23. Evidence: agent_work/adversarial/sol/evidence/237/.

- cluster.py outcome capture must be PUT-only; a GET has no request JSON body.
- storetool's byte inventory must permit the known 64 MiB rootfs (bound 128 MiB).
- GrantDTO holds the job ID in spec.job_id. Compare replay identities/specs; signed
  URLs and remaining budgets are transient. D23 stops at the first nonfitting job.
- run237-all.sh records exit receipts under /root/runs/flamethrower-2026-12-22/.
  A failure stops the chain; inspect the log and record invalid fixtures separately.
- The standard gate's restart target hardcodes the shared project. The campaign
  instead uses its owned restart overlay and runs the standard gate with integration
  explicitly pending; do not mistake that status for a full gate PASS.
