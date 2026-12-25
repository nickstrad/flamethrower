-- +goose Up
-- D38 (PLAN.md sections 3.2 and 13.2): the version an agent reported at its latest
-- Register, shown by `flame node ls`, /v1/status and `flame top`. '' for a node whose
-- agent predates D38 (it sends no version). Numbered 00003 because chunk n5-control
-- adds 00002 (drain_requested) on its own branch.
ALTER TABLE nodes ADD COLUMN agent_version text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE nodes DROP COLUMN agent_version;
