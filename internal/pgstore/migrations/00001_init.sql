-- +goose Up
-- Flamethrower's live and cached data (PLAN.md section 3.2). Nothing here may exist only
-- in Postgres unless the plan lists it as acceptable to lose. No now() anywhere: the
-- caller passes flamed's clock.

CREATE TABLE meta (
    id         integer PRIMARY KEY CHECK (id = 1),
    epoch_id   text NOT NULL CHECK (length(epoch_id) = 32),
    started_at timestamptz NOT NULL,
    reason     text NOT NULL
);

CREATE TABLE nodes (
    node_id            text PRIMARY KEY CHECK (length(node_id) = 32),
    name               text NOT NULL,
    arch               text NOT NULL CHECK (arch IN ('amd64', 'arm64')),
    capabilities       text[] NOT NULL,
    fc_version         text NOT NULL,
    cap_vcpus          integer NOT NULL CHECK (cap_vcpus >= 0),
    cap_mem_mib        integer NOT NULL CHECK (cap_mem_mib >= 0),
    cap_disk_mib       integer NOT NULL CHECK (cap_disk_mib >= 0),
    state              text NOT NULL CHECK (state IN ('ACTIVE', 'DRAINING', 'LOST', 'LEFT')),
    session_id         text CHECK (session_id IS NULL OR length(session_id) = 32),
    last_seq           bigint NOT NULL DEFAULT 0,
    last_heartbeat_at  timestamptz NOT NULL,
    drain_deadline     timestamptz,
    registered_at      timestamptz NOT NULL
);

CREATE TABLE sessions (
    session_id   text PRIMARY KEY CHECK (length(session_id) = 32),
    node_id      text NOT NULL REFERENCES nodes (node_id),
    started_at   timestamptz NOT NULL,
    ended_at     timestamptz,
    end_reason   text CHECK (end_reason IS NULL OR end_reason IN ('expired', 'superseded', 'deregistered', 'evicted')),
    -- The register request this session answered, so a repeat gets the same answer.
    register_hash text NOT NULL
);
CREATE INDEX sessions_node ON sessions (node_id);

CREATE TABLE jobs (
    job_id           text PRIMARY KEY CHECK (length(job_id) = 32),
    state            text NOT NULL CHECK (state IN ('ADMITTING', 'PENDING', 'RUNNING', 'FINALIZING', 'SUCCEEDED', 'FAILED', 'CANCELLED')),
    request_sha256   text NOT NULL CHECK (length(request_sha256) = 64),
    accepted_at      timestamptz NOT NULL,
    admit_deadline   timestamptz,
    spec             bytea NOT NULL,
    archs            text[] NOT NULL,
    requires         text[] NOT NULL,
    vcpus            integer NOT NULL,
    mem_mib          integer NOT NULL,
    disk_mib         integer NOT NULL,
    timeout_s        integer NOT NULL,
    max_attempts     integer NOT NULL,
    max_dispatches   integer NOT NULL,
    charged          integer NOT NULL DEFAULT 0 CHECK (charged >= 0),
    dispatched       integer NOT NULL DEFAULT 0 CHECK (dispatched >= 0),
    executions       integer NOT NULL DEFAULT 0 CHECK (executions >= 0),
    decision         bytea,
    reason           text,
    winner           text,
    exit_code        integer,
    decided_at       timestamptz,
    wait_reason      text,
    CHECK ((state = 'FINALIZING') <= (decision IS NOT NULL)),
    CHECK ((state IN ('SUCCEEDED', 'FAILED', 'CANCELLED')) <= (decision IS NOT NULL AND decided_at IS NOT NULL))
);
CREATE INDEX jobs_queue ON jobs (accepted_at, job_id) WHERE state = 'PENDING';
CREATE INDEX jobs_admitting ON jobs (admit_deadline) WHERE state = 'ADMITTING';
CREATE INDEX jobs_finalizing ON jobs (job_id) WHERE state = 'FINALIZING';
CREATE INDEX jobs_running ON jobs (job_id) WHERE state = 'RUNNING';

CREATE TABLE claims (
    claim_id    text PRIMARY KEY CHECK (length(claim_id) = 32),
    session_id  text NOT NULL REFERENCES sessions (session_id),
    claimed_at  timestamptz NOT NULL
);

CREATE TABLE attempts (
    attempt_id       text PRIMARY KEY CHECK (length(attempt_id) = 32),
    job_id           text NOT NULL REFERENCES jobs (job_id),
    ordinal          integer NOT NULL,
    node_id          text NOT NULL REFERENCES nodes (node_id),
    session_id       text NOT NULL REFERENCES sessions (session_id),
    claim_id         text NOT NULL REFERENCES claims (claim_id),
    state            text NOT NULL CHECK (state IN ('LEASED', 'RUNNING', 'SUCCEEDED', 'FAILED', 'TIMED_OUT', 'LOST', 'ABANDONED', 'CANCELLED')),
    vcpus            integer NOT NULL,
    mem_mib          integer NOT NULL,
    disk_mib         integer NOT NULL,
    granted_at       timestamptz NOT NULL,
    lease_expires_at timestamptz NOT NULL,
    deadline_at      timestamptz NOT NULL,
    stop_requested   boolean NOT NULL DEFAULT false,
    command_started  boolean NOT NULL DEFAULT false,
    -- settled: the attempt's loss or failure has been charged or it took part in a decision.
    settled          boolean NOT NULL DEFAULT false,
    exit_code        integer,
    reason           text,
    ended_at         timestamptz,
    UNIQUE (job_id, ordinal),
    CHECK (lease_expires_at <= deadline_at)
);
-- I2: at most one live attempt per job.
CREATE UNIQUE INDEX attempts_one_live ON attempts (job_id) WHERE state IN ('LEASED', 'RUNNING');
CREATE INDEX attempts_live_node ON attempts (node_id) WHERE state IN ('LEASED', 'RUNNING');
CREATE INDEX attempts_claim ON attempts (claim_id);
CREATE INDEX attempts_unsettled ON attempts (job_id) WHERE settled = false AND state = 'LOST';
CREATE INDEX attempts_expiry ON attempts (lease_expires_at) WHERE state IN ('LEASED', 'RUNNING');

CREATE TABLE job_events (
    id          bigserial PRIMARY KEY,
    job_id      text NOT NULL,
    attempt_id  text,
    node_id     text,
    at          timestamptz NOT NULL,
    actor       text NOT NULL,
    from_state  text,
    to_state    text NOT NULL,
    reason      text NOT NULL DEFAULT ''
);
CREATE INDEX job_events_job ON job_events (job_id, id);

-- +goose Down
DROP TABLE job_events;
DROP TABLE attempts;
DROP TABLE claims;
DROP TABLE jobs;
DROP TABLE sessions;
DROP TABLE nodes;
DROP TABLE meta;
