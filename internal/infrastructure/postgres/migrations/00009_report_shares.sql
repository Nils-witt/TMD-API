-- +goose Up
-- Reports shared with users (users.id) and groups (group names as in
-- Principal.Groups), who may read them besides their creator, their signing
-- users and the admin group. The creator or an admin changes the shares.
ALTER TABLE reports ADD COLUMN shared_users uuid[] NOT NULL DEFAULT '{}';
ALTER TABLE reports ADD COLUMN shared_groups text[] NOT NULL DEFAULT '{}';
CREATE INDEX reports_shared_users_idx ON reports USING gin (shared_users);
CREATE INDEX reports_shared_groups_idx ON reports USING gin (shared_groups);

-- +goose Down
DROP INDEX reports_shared_groups_idx;
DROP INDEX reports_shared_users_idx;
ALTER TABLE reports DROP COLUMN shared_groups;
ALTER TABLE reports DROP COLUMN shared_users;
