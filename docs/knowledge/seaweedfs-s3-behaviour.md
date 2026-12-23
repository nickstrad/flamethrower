# SeaweedFS 4.48 S3: behaviour the commit rule relies on

Verified: 2026-12-23 against the compose service (127.0.0.1:28333) by the objstore contract
suite (`objstoretest.Run`, `make test-int`) and `flame preflight`; Opus 5.5 build.

- `PUT` with `If-None-Match: *` on an existing key answers **412**, never 409; the stored
  bytes are the first writer's. `objstore` maps it to `ErrExists` (wraps `domain.ErrConflict`).
- Presigned PUTs that sign `If-None-Match: *` are honoured: second PUT 412. A dropped
  header, wrong key, wrong method or expired URL gets 403.
- Concurrent conditional writers to one key: one wins; losers are held ~1 s per step (up to
  ~6 s with 8 writers) before their 412. Size client timeouts accordingly.
- ETag is the quoted hex MD5 of the body.
- ListObjectsV2 order is not plain byte order where `/` meets a smaller byte
  (`k/a/x` sorts before `k/a-x`). Never rely on list order; sort client-side.
- An acknowledged write survives a container restart (`TestS3WriteSurvivesRestart`, run by
  `make test-s3-restart` in every gate since the repair round; first run vm-1, 2026-12-23).
