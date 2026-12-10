-- +goose Up
-- What a mission scope is used for: a real deployment (production, the
-- default, so existing scopes keep their meaning), an exercise (training) or
-- trying the system out (testing).
ALTER TABLE scopes ADD COLUMN type text NOT NULL DEFAULT 'production'
    CONSTRAINT scopes_type_check CHECK (type IN ('testing', 'training', 'production'));

-- +goose Down
ALTER TABLE scopes DROP COLUMN type;
