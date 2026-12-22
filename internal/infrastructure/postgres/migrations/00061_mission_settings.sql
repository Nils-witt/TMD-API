-- +goose Up
-- The admins' settings of the missions: the fields that must be filled in
-- when a mission is created, by their JSON names, besides occurred_event,
-- which always is. A single active row, created on the first change; without
-- one nothing else is required. The API checks the names, so a new field
-- needs no migration.
CREATE TABLE mission_settings (
    id              uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    required_fields text[] NOT NULL DEFAULT '{}' CHECK (array_position(required_fields, NULL) IS NULL),
    created_by    text NOT NULL,
    updated_by    text NOT NULL,
    created_by_id uuid REFERENCES users (id),
    updated_by_id uuid REFERENCES users (id),
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    created_function_id uuid REFERENCES user_functions (id),
    created_function    text NOT NULL DEFAULT '',
    created_scope_id    uuid REFERENCES scopes (id),
    created_scope       text NOT NULL DEFAULT '',
    updated_function_id uuid REFERENCES user_functions (id),
    updated_function    text NOT NULL DEFAULT '',
    updated_scope_id    uuid REFERENCES scopes (id),
    updated_scope       text NOT NULL DEFAULT '',
    deleted_at    timestamptz
);
CREATE UNIQUE INDEX mission_settings_singleton_key ON mission_settings ((true)) WHERE deleted_at IS NULL;

CREATE TRIGGER mission_settings_meta BEFORE INSERT OR UPDATE ON mission_settings
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER mission_settings_audit AFTER INSERT OR UPDATE OR DELETE ON mission_settings
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();

-- +goose Down
DROP TABLE mission_settings;
