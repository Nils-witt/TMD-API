-- +goose Up
-- Where the other instances reach the units server of an instance. The SPA
-- does not call it, so there is no mTLS variant.
ALTER TABLE instances ADD COLUMN units_url text NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE instances DROP COLUMN units_url;
