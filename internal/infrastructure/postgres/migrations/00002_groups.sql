-- +goose Up
-- Groups become their own entity, keyed by their canonical LDAP DN. Existing
-- memberships (users.groups, names only) are dropped; the next login or
-- LDAP sync of each user repopulates them.
CREATE TABLE groups (
    id         text PRIMARY KEY CHECK (id = lower(id)),
    name       text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE user_groups (
    user_id  text NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    group_id text NOT NULL REFERENCES groups (id) ON DELETE CASCADE,
    PRIMARY KEY (user_id, group_id)
);
CREATE INDEX user_groups_group_id_idx ON user_groups (group_id);

ALTER TABLE users DROP COLUMN groups;

-- +goose Down
ALTER TABLE users ADD COLUMN groups text[] NOT NULL DEFAULT '{}';
UPDATE users u SET groups = ARRAY(
    SELECT g.name FROM user_groups ug JOIN groups g ON g.id = ug.group_id
    WHERE ug.user_id = u.id ORDER BY g.name
);
DROP TABLE user_groups;
DROP TABLE groups;
