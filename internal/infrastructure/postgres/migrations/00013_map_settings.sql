-- +goose Up
-- The settings every map of the SPA starts with, changed by the admin group:
-- the tile server overlays (their map UUIDs, as the tile server names them)
-- switched on by default. A single active row, created on the first change;
-- without one there are no defaults. The default basemap is the map style
-- marked is_default.
CREATE TABLE map_settings (
    id               uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    default_overlays text[] NOT NULL DEFAULT '{}' CHECK (array_position(default_overlays, NULL) IS NULL),
    created_by       text NOT NULL,
    updated_by       text NOT NULL,
    created_at       timestamptz NOT NULL DEFAULT now(),
    updated_at       timestamptz NOT NULL DEFAULT now(),
    deleted_at       timestamptz
);
CREATE UNIQUE INDEX map_settings_singleton_key ON map_settings ((true)) WHERE deleted_at IS NULL;

CREATE TRIGGER map_settings_meta BEFORE INSERT OR UPDATE ON map_settings
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER map_settings_audit AFTER INSERT OR UPDATE OR DELETE ON map_settings
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();

-- +goose Down
DROP TABLE map_settings;
