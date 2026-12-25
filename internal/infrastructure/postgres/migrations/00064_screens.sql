-- +goose Up
-- Screens: browsers that show a dashboard without a user signed in. One
-- registers itself, and an operator links it to the scope of their session
-- until expires_at. Like a session a screen belongs to its instance and is no
-- entity: registering and being seen are not audited. What operators do is,
-- by the application, as credential_hash and last_seen must stay out of it.
CREATE TABLE screens (
    id              uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    -- Shown on the screen, so operators can tell which one they link.
    name            text NOT NULL UNIQUE CHECK (btrim(name) <> ''),
    -- SHA-256 of the credential, which is random and thus needs no slow hash.
    credential_hash bytea NOT NULL UNIQUE CHECK (octet_length(credential_hash) = 32),
    user_agent      text NOT NULL DEFAULT '' CHECK (char_length(user_agent) <= 500),
    created_at      timestamptz NOT NULL DEFAULT now(),
    last_seen       timestamptz NOT NULL DEFAULT now(),
    linked_at       timestamptz,
    expires_at      timestamptz,
    linked_by       uuid REFERENCES users (id),
    -- NULL while linked is the implicit Global scope.
    scope           uuid REFERENCES scopes (id),
    -- The UHS of the operator who let the screen show patients, if their
    -- function has one: the screen sees no more patients than they do.
    uhs             uuid REFERENCES uhs (id),
    patients        boolean NOT NULL DEFAULT false,
    messages        boolean NOT NULL DEFAULT false,
    -- What the operators sent: {"layout", "selection", "map"}.
    state           jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(state) = 'object'),
    -- Who sent state.map: the screen loads the overlays this user may see.
    map_by          uuid REFERENCES users (id),
    CHECK ((linked_at IS NULL) = (expires_at IS NULL)),
    CHECK (linked_at IS NOT NULL OR (linked_by IS NULL AND scope IS NULL AND uhs IS NULL
        AND NOT patients AND NOT messages AND state = '{}' AND map_by IS NULL))
);
CREATE INDEX screens_unlinked ON screens (last_seen) WHERE linked_at IS NULL;
CREATE INDEX screens_expiry ON screens (expires_at) WHERE linked_at IS NOT NULL;

-- +goose Down
DROP TABLE screens;
