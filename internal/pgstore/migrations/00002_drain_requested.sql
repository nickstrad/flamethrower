-- +goose Up
-- D27 (PLAN.md sections 2.4 and 13.1): a drain of a LOST node is remembered. The mark
-- lives only on a LOST node: the next Register of that node spends it (the node starts
-- DRAINING) and an evict clears it (the node has left).
ALTER TABLE nodes ADD COLUMN drain_requested boolean NOT NULL DEFAULT false;
ALTER TABLE nodes ADD CONSTRAINT nodes_drain_requested_only_lost CHECK (NOT drain_requested OR state = 'LOST');

-- +goose Down
ALTER TABLE nodes DROP CONSTRAINT nodes_drain_requested_only_lost;
ALTER TABLE nodes DROP COLUMN drain_requested;
