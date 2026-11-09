-- +goose Up
-- The basemaps the SPA's map widgets can show: MapLibre style JSON loaded by
-- the browser. At most one active style is the default; the application keeps
-- it at most one by clearing the others when one becomes the default.
CREATE TABLE map_styles (
    id         uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    name       text NOT NULL CHECK (btrim(name) <> ''),
    url        text NOT NULL CHECK (url ~ '^https://[^/?#]+'),
    is_default boolean NOT NULL DEFAULT false,
    created_by text NOT NULL,
    updated_by text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    deleted_at timestamptz
);
CREATE UNIQUE INDEX map_styles_name_key ON map_styles (lower(name)) WHERE deleted_at IS NULL;
CREATE UNIQUE INDEX map_styles_default_key ON map_styles (is_default) WHERE deleted_at IS NULL AND is_default;

CREATE TRIGGER map_styles_meta BEFORE INSERT OR UPDATE ON map_styles
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER map_styles_audit AFTER INSERT OR UPDATE OR DELETE ON map_styles
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();

-- The basemap.de vector styles, so a new installation has a map; admins may
-- change or delete them. They are recorded as changed by "migration".
SELECT set_config('app.actor', 'migration', true);
INSERT INTO map_styles (name, url, is_default) VALUES
    ('basemap.de Color', 'https://sgx.geodatenzentrum.de/gdz_basemapde_vektor/styles/bm_web_col.json', true),
    ('basemap.de Gray', 'https://sgx.geodatenzentrum.de/gdz_basemapde_vektor/styles/bm_web_gry.json', false),
    ('basemap.de Black and white', 'https://sgx.geodatenzentrum.de/gdz_basemapde_vektor/styles/bm_web_bin.json', false);

-- +goose Down
DROP TABLE map_styles;
