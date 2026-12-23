-- +goose Up
-- The platform is x86_64 only (PLAN.md D26): a node registers as amd64 or not at all.
-- control.Service.Register already refuses any other arch; this keeps the table in step.
ALTER TABLE nodes DROP CONSTRAINT nodes_arch_check;
ALTER TABLE nodes ADD CONSTRAINT nodes_arch_check CHECK (arch = 'amd64');

-- +goose Down
ALTER TABLE nodes DROP CONSTRAINT nodes_arch_check;
