-- +goose Up
-- The workflows run from the worker inbox (00046): the audit cursor of the
-- engine before it is no longer read. audit_log_type_id_idx stays: the audit
-- log API filters by entity type with it.
DROP TABLE workflow_cursor;

-- +goose Down
CREATE TABLE workflow_cursor (
    singleton     boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    last_audit_id uuid NOT NULL
);
