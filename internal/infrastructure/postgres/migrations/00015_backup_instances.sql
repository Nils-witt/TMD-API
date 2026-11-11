-- +goose Up
-- The go-backup-tool instances whose job and target states the SPA's menu
-- bar shows, proxied by /api/v1/backup-status; changed by the admin group.
-- jobs names the shown jobs in order; empty shows every job. Plain http is
-- allowed for loopback hosts only, so a token never travels in the clear.
CREATE TABLE backup_instances (
    id         uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    name       text NOT NULL CHECK (btrim(name) <> ''),
    url        text NOT NULL CHECK (url ~ '^(https://[^/?#]+|http://(localhost|127\.0\.0\.1|\[::1\])([:/]|$))'),
    jobs       text[] NOT NULL DEFAULT '{}' CHECK (array_position(jobs, NULL) IS NULL),
    created_by text NOT NULL,
    updated_by text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    deleted_at timestamptz
);
CREATE UNIQUE INDEX backup_instances_name_key ON backup_instances (lower(name)) WHERE deleted_at IS NULL;

CREATE TRIGGER backup_instances_meta BEFORE INSERT OR UPDATE ON backup_instances
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER backup_instances_audit AFTER INSERT OR UPDATE OR DELETE ON backup_instances
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();

-- The instances' go-backup-tool API tokens, apart from backup_instances and
-- without an audit trigger, as audit_row_change records every column and the
-- audit log is readable by the admins.
CREATE TABLE backup_instance_tokens (
    instance_id uuid PRIMARY KEY REFERENCES backup_instances (id),
    token       text NOT NULL CHECK (token <> '')
);

-- +goose Down
DROP TABLE backup_instance_tokens;
DROP TABLE backup_instances;
