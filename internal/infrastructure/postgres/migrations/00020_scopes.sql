-- +goose Up
-- Mission scopes: a catalog of named scopes a mission belongs to, managed by
-- admins like file_types. Not to be confused with dashboard_layouts.scope.
-- A mission without one (NULL) is in the implicit Global scope, so existing
-- missions need no backfill.
CREATE TABLE scopes (
    id         uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    name       text NOT NULL CHECK (btrim(name) <> ''),
    created_by text NOT NULL,
    updated_by text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    deleted_at timestamptz
);
CREATE UNIQUE INDEX scopes_name_key ON scopes (lower(name)) WHERE deleted_at IS NULL;

CREATE TRIGGER scopes_meta BEFORE INSERT OR UPDATE ON scopes
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER scopes_audit AFTER INSERT OR UPDATE OR DELETE ON scopes
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();

ALTER TABLE missions ADD COLUMN scope uuid REFERENCES scopes (id);

-- +goose Down
ALTER TABLE missions DROP COLUMN scope;
DROP TABLE scopes;
