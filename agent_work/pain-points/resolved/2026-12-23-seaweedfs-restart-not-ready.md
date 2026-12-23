# SeaweedFS answers nothing for ~15 s after `docker compose start`, and --wait does not know

Reporter: Opus 5.5, build slices 2–7, 2026-12-23.
Area: environment / harness

What happened: demo-s3 stopped SeaweedFS for 10 s and started it with
`docker compose up -d --wait seaweedfs`, which returned at once (the service has no
healthcheck). The next seven `flame job submit` calls failed (spec write refused) and the
harness then waited 10 minutes on jobs that did not exist.
Cost: ~20 minutes.
Workaround: the harness polls the S3 endpoint until it answers (19 s on vm-1); the CLI now
resends a submit on infrastructure errors.
Fix wanted: a healthcheck on the seaweedfs service in compose.yaml (e.g. wget the S3 port)
so `--wait` means ready.

Resolved (Opus 5.5, repair round, 2026-12-23): `compose.yaml` gives the seaweedfs service
a health check (`wget http://127.0.0.1:8333/healthz`), so `docker compose up --wait` now
waits until S3 answers. Takes effect the next time compose recreates the container.
