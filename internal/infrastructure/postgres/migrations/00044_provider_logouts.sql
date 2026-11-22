-- +goose Up
-- Sign-outs at the OpenID provider (back-channel logout tokens), received by
-- this service or announced by another one over the message broker. Not
-- entities: they are written by no user and expire. They revoke the access
-- tokens issued before issued_at; announced_at NULL is a logout this service
-- received and has still to announce (the outbox).
CREATE TABLE provider_logouts (
    id           text PRIMARY KEY CHECK (btrim(id) <> ''),
    issuer       text NOT NULL,
    subject      text NOT NULL DEFAULT '',
    sid          text NOT NULL DEFAULT '',
    issued_at    timestamptz NOT NULL,
    origin       text NOT NULL,
    received_at  timestamptz NOT NULL DEFAULT now(),
    announced_at timestamptz,
    CHECK (subject <> '' OR sid <> '')
);
CREATE INDEX provider_logouts_issued ON provider_logouts (issued_at);
CREATE INDEX provider_logouts_unannounced ON provider_logouts (received_at) WHERE announced_at IS NULL;

-- The access token that started a session, so that a logout ends it.
ALTER TABLE sessions
    ADD COLUMN subject  text NOT NULL DEFAULT '',
    ADD COLUMN oidc_sid text NOT NULL DEFAULT '';
CREATE INDEX sessions_subject ON sessions (subject) WHERE ended_at IS NULL AND subject <> '';
CREATE INDEX sessions_oidc_sid ON sessions (oidc_sid) WHERE ended_at IS NULL AND oidc_sid <> '';

-- +goose Down
DROP INDEX sessions_oidc_sid;
DROP INDEX sessions_subject;
ALTER TABLE sessions DROP COLUMN oidc_sid, DROP COLUMN subject;
DROP TABLE provider_logouts;
