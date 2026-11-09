-- +goose Up
-- An intermediate report, a watermarked PDF of a mission in any status, is
-- not stored. The API records that one was made as an audit entry of the
-- mission with this action, written by Go code rather than a trigger.
ALTER TABLE audit_log DROP CONSTRAINT audit_log_action_check;
ALTER TABLE audit_log ADD CONSTRAINT audit_log_action_check
    CHECK (action IN ('create', 'update', 'delete', 'intermediate_report'));

-- +goose Down
DELETE FROM audit_log WHERE action = 'intermediate_report';
ALTER TABLE audit_log DROP CONSTRAINT audit_log_action_check;
ALTER TABLE audit_log ADD CONSTRAINT audit_log_action_check
    CHECK (action IN ('create', 'update', 'delete'));
