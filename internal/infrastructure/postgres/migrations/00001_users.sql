-- +goose Up
CREATE TABLE users (
    id         text PRIMARY KEY,
    username   text UNIQUE CHECK (username = lower(username)),
    email      text NOT NULL DEFAULT '',
    name       text NOT NULL DEFAULT '',
    groups     text[] NOT NULL DEFAULT '{}',
    disabled   boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE users;
