-- +goose Up
-- The outbox of the user.disabled events (unification plan D46, D47). The
-- LDAP sync adds a row in the same transaction as it disables a user. A row
-- stays until the user's static tokens are revoked here (revoked_at) and,
-- with a message broker, the event is published on the tmd.users exchange
-- for the other services, which revoke theirs. Delivery state, not an
-- entity: rows are short-lived and not audited.
CREATE TABLE disabled_user_events (
    directory_id text PRIMARY KEY CHECK (directory_id <> ''),
    disabled_at  timestamptz NOT NULL,
    revoked_at   timestamptz
);

-- +goose Down
DROP TABLE disabled_user_events;
