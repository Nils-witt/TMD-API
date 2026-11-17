-- +goose Up
-- The frontend views a session of a user function may use, and the pages its
-- responsive view shows (the settings page is always shown). Checked by the
-- use case; they only steer the frontend.
ALTER TABLE user_functions
    ADD COLUMN views text[] NOT NULL DEFAULT '{desktop,responsive}' CHECK (cardinality(views) > 0),
    ADD COLUMN responsive_pages text[] NOT NULL DEFAULT '{missions,archive,map,reports}';

-- +goose Down
ALTER TABLE user_functions DROP COLUMN views, DROP COLUMN responsive_pages;
