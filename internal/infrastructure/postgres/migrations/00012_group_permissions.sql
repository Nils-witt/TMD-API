-- +goose Up
-- Permissions granted to directory groups by the admins (see
-- domain.GrantablePermissions). A revoked grant is soft-deleted; granting it
-- again inserts a new row.
CREATE TABLE group_permissions (
    id         uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    group_id   uuid NOT NULL REFERENCES groups (id),
    permission text NOT NULL CHECK (btrim(permission) <> ''),
    created_by text NOT NULL,
    updated_by text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    deleted_at timestamptz
);
CREATE UNIQUE INDEX group_permissions_key ON group_permissions (group_id, permission) WHERE deleted_at IS NULL;

CREATE TRIGGER group_permissions_meta BEFORE INSERT OR UPDATE ON group_permissions
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER group_permissions_audit AFTER INSERT OR UPDATE OR DELETE ON group_permissions
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();

-- +goose Down
DROP TABLE group_permissions;
