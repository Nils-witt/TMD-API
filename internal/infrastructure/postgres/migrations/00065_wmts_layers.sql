-- +goose Up
-- WMTS layers the SPA's maps offer as overlays. The browser loads the tiles
-- itself, from tile_url: a template with {z} (or {zz}, the zoom level in two
-- digits), {x} and {y} in Web Mercator, which the SPA made from the capabilities document when the layer was added.
CREATE TABLE wmts_layers (
    id               uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    name             text NOT NULL CHECK (btrim(name) <> ''),
    description      text NOT NULL DEFAULT '',
    capabilities_url text NOT NULL CHECK (capabilities_url ~ '^https://[^/?#]+'),
    layer            text NOT NULL CHECK (btrim(layer) <> ''),
    tile_url         text NOT NULL CHECK (tile_url ~ '^https://[^/?#]+'),
    tile_size        integer NOT NULL CHECK (tile_size IN (256, 512)),
    min_zoom         integer NOT NULL,
    max_zoom         integer NOT NULL,
    west             double precision NOT NULL,
    south            double precision NOT NULL,
    east             double precision NOT NULL,
    north            double precision NOT NULL,
    attribution      text NOT NULL DEFAULT '',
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
    deleted_at    timestamptz,
    CONSTRAINT wmts_layers_zoom_check CHECK (min_zoom >= 0 AND min_zoom <= max_zoom AND max_zoom <= 24),
    CONSTRAINT wmts_layers_bounds_check CHECK (west >= -180 AND west < east AND east <= 180
        AND south >= -90 AND south < north AND north <= 90)
);
CREATE UNIQUE INDEX wmts_layers_name_key ON wmts_layers (lower(name)) WHERE deleted_at IS NULL;

CREATE TRIGGER wmts_layers_meta BEFORE INSERT OR UPDATE ON wmts_layers
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER wmts_layers_audit AFTER INSERT OR UPDATE OR DELETE ON wmts_layers
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();

-- +goose Down
DROP TABLE wmts_layers;
