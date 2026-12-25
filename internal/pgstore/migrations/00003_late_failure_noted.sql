-- +goose Up
-- D30 (PLAN.md sections 2.2 and 13.1): a failure reported for an attempt that is already
-- LOST is kept as detail, once. This column is the replay marker: a repeated Complete
-- finds it set and adds nothing. It is not derived from the reason text, which may hold
-- an agent's own words (a `stopped:` reason from a heartbeat).
ALTER TABLE attempts ADD COLUMN late_failure_noted boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE attempts DROP COLUMN late_failure_noted;
