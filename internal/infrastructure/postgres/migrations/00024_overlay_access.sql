-- +goose Up
-- Who may see a tile server overlay, set by the admin group. An overlay
-- without a row is open to every caller; with one, only to the users
-- (users.id) and members of the groups (names as in the token) listed, and to
-- the admin group. Opening it again deletes the row.
CREATE TABLE overlay_access (
    id         uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    overlay_id uuid NOT NULL,
    users      uuid[] NOT NULL DEFAULT '{}' CHECK (array_position(users, NULL) IS NULL),
    groups     text[] NOT NULL DEFAULT '{}' CHECK (array_position(groups, NULL) IS NULL),
    created_by text NOT NULL,
    updated_by text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    deleted_at timestamptz
);
CREATE UNIQUE INDEX overlay_access_overlay_key ON overlay_access (overlay_id) WHERE deleted_at IS NULL;

CREATE TRIGGER overlay_access_meta BEFORE INSERT OR UPDATE ON overlay_access
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER overlay_access_audit AFTER INSERT OR UPDATE OR DELETE ON overlay_access
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();

-- +goose Down
DROP TABLE overlay_access;
