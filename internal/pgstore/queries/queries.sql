-- name: GetMeta :one
SELECT epoch_id, started_at, reason FROM meta WHERE id = 1;

-- name: InsertMeta :execrows
INSERT INTO meta (id, epoch_id, started_at, reason) VALUES (1, $1, $2, $3) ON CONFLICT (id) DO NOTHING;

-- name: InsertJob :execrows
INSERT INTO jobs (job_id, state, request_sha256, accepted_at, admit_deadline, spec, archs, requires,
                  vcpus, mem_mib, disk_mib, timeout_s, max_attempts, max_dispatches)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
ON CONFLICT (job_id) DO NOTHING;

-- name: GetJob :one
SELECT * FROM jobs WHERE job_id = $1;

-- name: GetJobForUpdate :one
-- The job's row lock. FOR NO KEY UPDATE, like every explicit node and job lock here: it
-- excludes every other writer and locker of the row exactly as FOR UPDATE does, but not
-- the FOR KEY SHARE a foreign-key check takes. Postgres runs that check when an attempt
-- is inserted, and again whenever one transaction updates the same attempt row twice
-- (MarkCommandStarted then FinishAttempt, MarkStarted then RenewLease); against FOR
-- UPDATE it would wait on the attempt's node and job rows, out of the node, job, attempt
-- order, and deadlock (D29; internal/control/lockorder_int_test.go). No node or job key
-- is ever updated, and a job row is deleted only while ADMITTING, before any attempt.
SELECT * FROM jobs WHERE job_id = $1 FOR NO KEY UPDATE;

-- name: ConfirmJobPending :execrows
UPDATE jobs SET state = 'PENDING', spec = $2, accepted_at = $3, request_sha256 = $4, admit_deadline = NULL
WHERE job_id = $1 AND state = 'ADMITTING';

-- name: DeleteAdmitting :execrows
DELETE FROM jobs WHERE job_id = $1 AND state = 'ADMITTING';

-- name: ExpiredAdmitting :many
SELECT * FROM jobs WHERE state = 'ADMITTING' AND admit_deadline <= $1 ORDER BY admit_deadline LIMIT $2;

-- name: ListJobs :many
SELECT * FROM jobs WHERE job_id > $1 ORDER BY job_id LIMIT $2;

-- name: SetJobState :execrows
UPDATE jobs SET state = sqlc.arg(to_state) WHERE job_id = $1 AND state = sqlc.arg(from_state);

-- name: SetWaitReason :exec
UPDATE jobs SET wait_reason = $2 WHERE job_id = $1;

-- name: DispatchJob :execrows
UPDATE jobs SET state = 'RUNNING', dispatched = dispatched + 1, wait_reason = NULL
WHERE job_id = $1 AND state = 'PENDING';

-- name: ChargeJob :exec
UPDATE jobs SET charged = charged + 1 WHERE job_id = $1;

-- name: CountExecution :exec
UPDATE jobs SET executions = executions + 1 WHERE job_id = $1;

-- name: StoreDecision :execrows
UPDATE jobs SET state = 'FINALIZING', decision = $2 WHERE job_id = $1 AND state IN ('PENDING', 'RUNNING');

-- name: ReplaceDecision :execrows
UPDATE jobs SET decision = $2 WHERE job_id = $1 AND state = 'FINALIZING';

-- name: ConfirmTerminal :execrows
UPDATE jobs SET state = sqlc.arg(to_state), decision = $2, reason = $3, winner = $4, exit_code = $5, decided_at = $6
WHERE job_id = $1 AND state = 'FINALIZING';

-- name: Finalizing :many
SELECT * FROM jobs WHERE state = 'FINALIZING' ORDER BY job_id LIMIT $1;

-- name: PendingCandidates :many
-- Jobs this node may run, oldest first (D23); jobs larger than the node's total capacity
-- are skipped. Locked so a concurrent claim or decision cannot take the same job. Not
-- SKIP LOCKED: a claim on another node waits for the jobs a concurrent claim holds and
-- then sees which it took, so it never passes over an older job that is still PENDING.
SELECT * FROM jobs
WHERE state = 'PENDING'
  AND sqlc.arg(arch)::text = ANY (archs)
  AND requires <@ coalesce(sqlc.arg(caps)::text[], ARRAY[]::text[])
  AND vcpus <= sqlc.arg(cap_vcpus) AND mem_mib <= sqlc.arg(cap_mem) AND disk_mib <= sqlc.arg(cap_disk)
ORDER BY accepted_at, job_id
LIMIT sqlc.arg(lim)
FOR NO KEY UPDATE;

-- name: OrphanRunning :many
-- Jobs RUNNING with no live attempt and no LOST attempt still to settle.
SELECT j.job_id FROM jobs j
WHERE j.state = 'RUNNING'
  AND NOT EXISTS (SELECT 1 FROM attempts a WHERE a.job_id = j.job_id
                  AND (a.state IN ('LEASED', 'RUNNING') OR (a.state = 'LOST' AND NOT a.settled)))
ORDER BY j.job_id LIMIT $1;

-- name: InsertAttempt :exec
INSERT INTO attempts (attempt_id, job_id, ordinal, node_id, session_id, claim_id, state, vcpus, mem_mib, disk_mib,
                      granted_at, lease_expires_at, deadline_at)
VALUES ($1, $2, $3, $4, $5, $6, 'LEASED', $7, $8, $9, $10, $11, $12);

-- name: GetAttempt :one
SELECT * FROM attempts WHERE attempt_id = $1;

-- name: GetAttemptForUpdate :one
SELECT * FROM attempts WHERE attempt_id = $1 FOR UPDATE;

-- name: JobAttempts :many
SELECT * FROM attempts WHERE job_id = $1 ORDER BY ordinal;

-- name: JobAttemptsForUpdate :many
SELECT * FROM attempts WHERE job_id = $1 ORDER BY ordinal FOR UPDATE;

-- name: ClaimAttempts :many
SELECT * FROM attempts WHERE claim_id = $1 ORDER BY ordinal, attempt_id;

-- name: NodeReservations :one
SELECT coalesce(sum(vcpus), 0)::int AS vcpus, coalesce(sum(mem_mib), 0)::int AS mem_mib,
       coalesce(sum(disk_mib), 0)::int AS disk_mib
FROM attempts WHERE node_id = $1 AND state IN ('LEASED', 'RUNNING');

-- name: RenewLease :execrows
-- Renewal: only a live, unexpired lease of this session; never past the deadline.
UPDATE attempts SET lease_expires_at = least(sqlc.arg(new_expiry)::timestamptz, deadline_at)
WHERE attempt_id = $1 AND session_id = $2 AND state IN ('LEASED', 'RUNNING')
  AND lease_expires_at > sqlc.arg(now)::timestamptz;

-- name: MarkStarted :execrows
UPDATE attempts SET state = 'RUNNING', command_started = true
WHERE attempt_id = $1 AND session_id = $2 AND state = 'LEASED';

-- name: MarkCommandStarted :execrows
-- An outcome says the command started; counted once (the heartbeat may have missed it).
UPDATE attempts SET command_started = true WHERE attempt_id = $1 AND NOT command_started;

-- name: ExpireLeases :many
-- Expiry: the opposite side of RenewLease's comparison, so exactly one of them matches.
UPDATE attempts SET state = 'LOST', reason = 'lease_expired', ended_at = sqlc.arg(now)::timestamptz
WHERE attempt_id IN (SELECT a.attempt_id FROM attempts a
                     WHERE a.state IN ('LEASED', 'RUNNING') AND a.lease_expires_at <= sqlc.arg(now)::timestamptz
                     ORDER BY a.lease_expires_at LIMIT sqlc.arg(lim) FOR UPDATE SKIP LOCKED)
  AND state IN ('LEASED', 'RUNNING') AND lease_expires_at <= sqlc.arg(now)::timestamptz
RETURNING *;

-- name: LoseAttempt :one
-- Guarded transition to LOST (or CANCELLED when a stop had been requested) for an
-- attempt its session reported stopped, or whose session ended.
UPDATE attempts SET state = CASE WHEN stop_requested THEN 'CANCELLED' ELSE 'LOST' END,
                    settled = stop_requested, reason = $2, ended_at = $3
WHERE attempt_id = $1 AND state IN ('LEASED', 'RUNNING')
RETURNING *;

-- name: AbandonAttempt :one
-- Release (D28): only an attempt whose lease is still live is handed back. The comparison
-- is RenewLease's, so an attempt is abandoned only while it could still be renewed.
UPDATE attempts SET state = 'ABANDONED', settled = true, reason = 'released', ended_at = sqlc.arg(now)::timestamptz
WHERE attempt_id = $1 AND session_id = $2 AND state IN ('LEASED', 'RUNNING')
  AND lease_expires_at > sqlc.arg(now)::timestamptz
RETURNING *;

-- name: ExpireReleasedAttempt :one
-- Release of an attempt whose lease has expired (D28): the transition the reaper's
-- ExpireLeases would make, for this one attempt, so the reaper's tick does not decide
-- between charged and uncharged. The opposite side of AbandonAttempt's comparison.
UPDATE attempts SET state = 'LOST', reason = 'lease_expired', ended_at = sqlc.arg(now)::timestamptz
WHERE attempt_id = $1 AND session_id = $2 AND state IN ('LEASED', 'RUNNING')
  AND lease_expires_at <= sqlc.arg(now)::timestamptz
RETURNING *;

-- name: FinishAttempt :execrows
-- A failure outcome ends a live attempt. An attempt that is already LOST stays LOST
-- (D30; section 2.2 has no LOST -> FAILED edge): see NoteLateFailure.
UPDATE attempts SET state = sqlc.arg(to_state), reason = $2, exit_code = $3, ended_at = $4, settled = true
WHERE attempt_id = $1 AND state IN ('LEASED', 'RUNNING') AND NOT settled;

-- name: NoteLateFailure :exec
-- D30: a failure reported for an attempt that is already LOST is detail only. The
-- reported exit code is kept and the reported reason is appended to the reason the
-- attempt was lost for; state, ended_at and the charge are untouched. It is noted once:
-- late_failure_noted is the replay marker, a column of its own, because the loss reason
-- may hold an agent's free text (a `stopped:` reason) and cannot be searched for one.
UPDATE attempts SET exit_code = sqlc.narg(exit_code),
                    reason = coalesce(reason, 'lost') || '; reported ' || sqlc.arg(reported)::text,
                    late_failure_noted = true
WHERE attempt_id = $1 AND state = 'LOST' AND NOT late_failure_noted;

-- name: SettleAttempt :exec
UPDATE attempts SET settled = true WHERE attempt_id = $1;

-- name: CancelLiveAttempts :exec
UPDATE attempts SET stop_requested = true
WHERE job_id = $1 AND state IN ('LEASED', 'RUNNING') AND attempt_id <> sqlc.arg(keep)::text;

-- name: SetStopRequested :exec
UPDATE attempts SET stop_requested = true WHERE attempt_id = $1;

-- name: CloseJobAttempts :exec
-- After a decision is confirmed: attempts that are still live stay live until their
-- agent confirms the stop or the lease runs out; settled LOST attempts are untouched.
UPDATE attempts SET settled = true WHERE job_id = $1 AND state NOT IN ('LEASED', 'RUNNING');

-- name: UnsettledLost :many
SELECT * FROM attempts WHERE state = 'LOST' AND NOT settled ORDER BY ended_at LIMIT $1;

-- name: SessionLiveAttempts :many
SELECT * FROM attempts WHERE session_id = $1 AND state IN ('LEASED', 'RUNNING') ORDER BY attempt_id FOR UPDATE;

-- name: LockJobsOfAttempts :many
-- D29: lock order is job, then attempt. A heartbeat names attempts, so it first locks
-- the jobs of every attempt it may write, in the queue's order (the order
-- PendingCandidates locks jobs in), and only then touches attempt rows.
SELECT j.job_id FROM jobs j
WHERE j.job_id IN (SELECT a.job_id FROM attempts a
                   WHERE a.attempt_id = ANY (sqlc.arg(ids)::text[]) AND a.session_id = sqlc.arg(session_id))
ORDER BY j.accepted_at, j.job_id
FOR NO KEY UPDATE;

-- name: SessionAttemptsByIDs :many
SELECT * FROM attempts WHERE attempt_id = ANY (sqlc.arg(ids)::text[]);

-- name: GetNodeForUpdate :one
-- The node's row lock, the first lock of every membership transaction. FOR NO KEY UPDATE:
-- see GetJobForUpdate.
SELECT * FROM nodes WHERE node_id = $1 FOR NO KEY UPDATE;

-- name: GetNode :one
SELECT * FROM nodes WHERE node_id = $1;

-- name: InsertNode :exec
INSERT INTO nodes (node_id, name, arch, capabilities, fc_version, cap_vcpus, cap_mem_mib, cap_disk_mib, state,
                   session_id, last_seq, last_heartbeat_at, registered_at)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, 'ACTIVE', $9, 0, $10, $10);

-- name: UpdateNodeSession :exec
-- A node row takes a new session. It starts ACTIVE, or DRAINING with a deadline when a
-- drain waits for it: asked of it while it was LOST, kept when it vanished while
-- DRAINING, or still running on the session this one supersedes (D27). Either way the
-- mark is spent.
UPDATE nodes SET name = $2, arch = $3, capabilities = $4, fc_version = $5, cap_vcpus = $6, cap_mem_mib = $7,
                 cap_disk_mib = $8, state = sqlc.arg(state), session_id = $9, last_seq = 0, last_heartbeat_at = $10,
                 drain_deadline = sqlc.narg(drain_deadline), drain_requested = false
WHERE node_id = $1;

-- name: SetNodeState :exec
-- Every state change other than a new session. It writes the drain mark too: true only
-- when a DRAINING node's session expires (the node is LOST and its drain is kept for its
-- next Register, D27), false for every other change. The mark lives only on a LOST node.
UPDATE nodes SET state = $2, session_id = sqlc.narg(session_id), drain_deadline = sqlc.narg(drain_deadline),
                 drain_requested = sqlc.arg(drain_requested)
WHERE node_id = $1;

-- name: RequestDrain :exec
-- D27: remember a drain asked of a LOST node until it registers again.
UPDATE nodes SET drain_requested = true WHERE node_id = $1 AND state = 'LOST';

-- name: AcceptBeat :execrows
UPDATE nodes SET last_seq = $3, last_heartbeat_at = $4
WHERE node_id = $1 AND session_id = $2 AND last_seq < $3;

-- name: ListNodes :many
SELECT * FROM nodes ORDER BY name, node_id;

-- name: ListNodesPage :many
-- /v1/nodes pages by node ID, as the job list pages by job ID.
SELECT * FROM nodes WHERE node_id > $1 ORDER BY node_id LIMIT $2;

-- name: StatusNodes :many
-- The node rows of a status snapshot, bounded: nodes with a session first (the ones an
-- operator is watching), then by name.
SELECT * FROM nodes ORDER BY (session_id IS NULL), name, node_id LIMIT $1;

-- name: ExpiredNodes :many
SELECT * FROM nodes WHERE session_id IS NOT NULL AND last_heartbeat_at <= $1 ORDER BY node_id FOR NO KEY UPDATE SKIP LOCKED;

-- name: InsertSession :exec
INSERT INTO sessions (session_id, node_id, started_at, register_hash) VALUES ($1, $2, $3, $4);

-- name: GetSession :one
SELECT * FROM sessions WHERE session_id = $1;

-- name: EndSession :exec
UPDATE sessions SET ended_at = $2, end_reason = $3 WHERE session_id = $1 AND ended_at IS NULL;

-- name: InsertClaim :execrows
INSERT INTO claims (claim_id, session_id, claimed_at) VALUES ($1, $2, $3) ON CONFLICT (claim_id) DO NOTHING;

-- name: GetClaim :one
SELECT * FROM claims WHERE claim_id = $1;

-- name: InsertEvent :exec
INSERT INTO job_events (job_id, attempt_id, node_id, at, actor, from_state, to_state, reason)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8);

-- name: JobEvents :many
SELECT * FROM job_events WHERE job_id = $1 ORDER BY id LIMIT $2;

-- name: WinAttempt :execrows
UPDATE attempts SET state = 'SUCCEEDED', reason = 'ok', exit_code = 0, ended_at = $2, settled = true
WHERE attempt_id = $1 AND state IN ('LEASED', 'RUNNING', 'LOST');

-- name: LiveAttemptCount :one
SELECT count(*)::int FROM attempts WHERE job_id = $1 AND state IN ('LEASED', 'RUNNING');

-- name: StateCounts :many
-- Snapshot: jobs by state (with the oldest accepted_at) and nodes by state and arch.
SELECT 'job'::text AS kind, state, ''::text AS arch, count(*)::bigint AS n, min(accepted_at)::timestamptz AS oldest
FROM jobs GROUP BY state
UNION ALL
SELECT 'node'::text, state, arch, count(*)::bigint, NULL::timestamptz FROM nodes GROUP BY state, arch;

-- name: NodeUsage :many
SELECT node_id, count(*)::int AS attempts, sum(vcpus)::int AS vcpus, sum(mem_mib)::int AS mem_mib,
       sum(disk_mib)::int AS disk_mib
FROM attempts WHERE state IN ('LEASED', 'RUNNING') GROUP BY node_id ORDER BY node_id;

-- name: LiveAttempts :many
SELECT * FROM attempts WHERE state IN ('LEASED', 'RUNNING') ORDER BY granted_at, attempt_id LIMIT $1;

-- name: PruneEvents :execrows
-- Retention: events older than the cutoff of a job that is gone, or terminal since then.
DELETE FROM job_events WHERE id IN (
    SELECT e.id FROM job_events e LEFT JOIN jobs j ON j.job_id = e.job_id
    WHERE e.at <= sqlc.arg(cutoff)::timestamptz
      AND (j.job_id IS NULL
           OR (j.state IN ('SUCCEEDED', 'FAILED', 'CANCELLED') AND j.decided_at <= sqlc.arg(cutoff)::timestamptz))
    ORDER BY e.id LIMIT sqlc.arg(lim));

-- name: CapEvents :execrows
-- Retention: a job keeps the first and last `keep` of its events.
DELETE FROM job_events WHERE id IN (
    SELECT r.id FROM (
        SELECT e.id, row_number() OVER (PARTITION BY e.job_id ORDER BY e.id) AS n,
               count(*) OVER (PARTITION BY e.job_id) AS total
        FROM job_events e
        WHERE e.job_id IN (SELECT c.job_id FROM job_events c GROUP BY c.job_id
                           HAVING count(*) > 2 * sqlc.arg(keep)::bigint LIMIT 16)
    ) r
    WHERE r.n > sqlc.arg(keep)::bigint AND r.n <= r.total - sqlc.arg(keep)::bigint
    LIMIT sqlc.arg(lim));

-- name: RebuildTerminal :execrows
-- Rebuild (PLAN.md 3.2, I10): a job whose result.json exists takes the result's state.
UPDATE jobs SET state = sqlc.arg(to_state), decision = $2, reason = $3, winner = $4, exit_code = $5, decided_at = $6
WHERE job_id = $1 AND state IN ('ADMITTING', 'PENDING');
