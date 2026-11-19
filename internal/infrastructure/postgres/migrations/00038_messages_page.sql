-- +goose Up
-- New user functions show the responsive Messages page too; existing ones
-- keep their pages until an admin adds it.
ALTER TABLE user_functions ALTER COLUMN responsive_pages SET DEFAULT '{missions,archive,map,reports,messages}';

-- +goose Down
ALTER TABLE user_functions ALTER COLUMN responsive_pages SET DEFAULT '{missions,archive,map,reports}';
