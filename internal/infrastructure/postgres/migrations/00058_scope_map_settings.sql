-- +goose Up
-- The overlays a mission scope's maps start with, set by a function holding
-- maps.scope_overlays while working in the scope. A scope without a row takes
-- its nearest parent's, and a scope tree without any the global
-- map_settings.default_overlays. One active row per scope.
CREATE TABLE scope_map_settings (
    id               uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    scope            uuid NOT NULL REFERENCES scopes (id),
    default_overlays text[] NOT NULL DEFAULT '{}' CHECK (array_position(default_overlays, NULL) IS NULL),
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
CREATE UNIQUE INDEX scope_map_settings_scope_key ON scope_map_settings (scope) WHERE deleted_at IS NULL;

CREATE TRIGGER scope_map_settings_meta BEFORE INSERT OR UPDATE ON scope_map_settings
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER scope_map_settings_audit AFTER INSERT OR UPDATE OR DELETE ON scope_map_settings
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();

-- +goose Down
DROP TABLE scope_map_settings;
