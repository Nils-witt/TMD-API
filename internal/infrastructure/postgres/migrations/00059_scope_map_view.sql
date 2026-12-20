-- +goose Up
-- A scope may also set the view its maps start at (center and zoom). Overlays
-- and view are inherited each on its own: NULL is "take the parent's", so the
-- overlays become nullable too. A row keeps at least one of the two.
ALTER TABLE scope_map_settings
    ALTER COLUMN default_overlays DROP NOT NULL,
    ALTER COLUMN default_overlays DROP DEFAULT,
    ADD COLUMN default_latitude  double precision CHECK (default_latitude BETWEEN -90 AND 90),
    ADD COLUMN default_longitude double precision CHECK (default_longitude BETWEEN -180 AND 180),
    ADD COLUMN default_zoom      double precision CHECK (default_zoom BETWEEN 0 AND 22),
    ADD CONSTRAINT scope_map_settings_view_whole CHECK (
        (default_latitude IS NULL) = (default_longitude IS NULL) AND (default_latitude IS NULL) = (default_zoom IS NULL)),
    ADD CONSTRAINT scope_map_settings_not_empty CHECK (
        deleted_at IS NOT NULL OR default_overlays IS NOT NULL OR default_latitude IS NOT NULL);

-- +goose Down
-- Rows that only set a view go; the others keep their overlays.
UPDATE scope_map_settings SET deleted_at = now() WHERE deleted_at IS NULL AND default_overlays IS NULL;
UPDATE scope_map_settings SET default_overlays = '{}' WHERE default_overlays IS NULL;
ALTER TABLE scope_map_settings
    DROP CONSTRAINT scope_map_settings_not_empty,
    DROP CONSTRAINT scope_map_settings_view_whole,
    DROP COLUMN default_zoom,
    DROP COLUMN default_longitude,
    DROP COLUMN default_latitude,
    ALTER COLUMN default_overlays SET DEFAULT '{}',
    ALTER COLUMN default_overlays SET NOT NULL;
