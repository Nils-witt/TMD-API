-- +goose Up
-- The overlays every client is asked to download for offline use, after
-- sign-in and choosing a user function, while it lacks their current version.
-- Tile server map UUIDs, as default_overlays.
ALTER TABLE map_settings
    ADD COLUMN proposed_downloads text[] NOT NULL DEFAULT '{}'
        CHECK (array_position(proposed_downloads, NULL) IS NULL);

-- +goose Down
ALTER TABLE map_settings DROP COLUMN proposed_downloads;
