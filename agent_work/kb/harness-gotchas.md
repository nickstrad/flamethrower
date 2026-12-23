# Writing slice harnesses (scripts/demo-sN.sh): gotchas

Added by Opus 5.5, build, 2026-12-23. Evidence: the runs named below.

- Use `scripts/lib-demo.sh`: a schema and bucket prefix per run, PIDs recorded and killed
  only by recorded PID after a cwd check, every start/kill logged to `$W/logs/procs.log`,
  `DEMO_KEEP=1` keeps the work dir.
- An agent crash or takeover charges every attempt that agent holds (D10). demo-s3's first
  version crashed agents back to back while a 15 s job was on the node; that job was
  charged three times and failed. Run each crash with only its own job on the node.
- `docker compose up --wait seaweedfs` returns before S3 answers (no healthcheck): poll
  the endpoint. Seven submits sent right then were lost until the CLI learned to resend.
- `flame job submit` now resends on infrastructure errors, so "the client died with
  flamed" must be simulated by killing the client (demo-s3 does).
- A submit can print `job_id` and still be refused (e.g. an arch the image lacks): check
  its exit status, or the harness waits on a job that does not exist (demo-s4's first run
  waited ~5 minutes).
- The guest's wall clock tracks the host's; busybox `date` has no `%N`, use
  `adjtimex` (tv_sec/tv_usec) for sub-second guest timestamps (demo-s6).
- The first grant on a node stages ~110 MB (kernel + rootfs) into the cache, so an attempt
  sits in LEASED long enough to catch it there (demo-s4's kill "during launch").
- A late Complete from an old epoch is hard to time (the agent needs flamed for signed
  upload URLs, and is fenced on return), so demo-s7 replays one with curl.
