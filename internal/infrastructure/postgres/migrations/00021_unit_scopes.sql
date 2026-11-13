-- +goose Up
-- The mission scope (scopes) each unit of the units server belongs to. A
-- unit has at most one (unit_scopes_unit_key); without a row it is in the
-- implicit Global scope, so moving it there deletes its row.
CREATE TABLE unit_scopes (
    id         uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    unit_id    text NOT NULL CHECK (btrim(unit_id) <> '' AND char_length(unit_id) <= 200),
    scope      uuid NOT NULL REFERENCES scopes (id),
    created_by text NOT NULL,
    updated_by text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    deleted_at timestamptz
);
CREATE UNIQUE INDEX unit_scopes_unit_key ON unit_scopes (unit_id) WHERE deleted_at IS NULL;

CREATE TRIGGER unit_scopes_meta BEFORE INSERT OR UPDATE ON unit_scopes
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER unit_scopes_audit AFTER INSERT OR UPDATE OR DELETE ON unit_scopes
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();

-- +goose Down
DROP TABLE unit_scopes;
