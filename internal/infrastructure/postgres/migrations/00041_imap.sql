-- +goose Up
-- Messages from IMAP: admins (imap.manage) configure IMAP accounts; the API
-- fetches new mail from each and turns each mail into a message to the user
-- functions whose email addresses it was sent to.

-- An IMAP account. Only mail arriving after the account was created or
-- re-enabled is imported (imap_account_state.baseline_at). The password is
-- kept encrypted in imap_account_secrets. poll_interval (seconds) is used
-- when the server lacks IDLE. scope is the scope the messages are written
-- in, NULL for Global.
CREATE TABLE imap_accounts (
    id            uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    name          text NOT NULL CHECK (btrim(name) <> '' AND char_length(name) <= 100),
    enabled       boolean NOT NULL DEFAULT false,
    host          text NOT NULL CHECK (btrim(host) <> '' AND char_length(host) <= 255),
    port          integer NOT NULL CHECK (port BETWEEN 1 AND 65535),
    tls_mode      text NOT NULL CHECK (tls_mode IN ('tls', 'starttls', 'none')),
    skip_verify   boolean NOT NULL DEFAULT false,
    username      text NOT NULL CHECK (btrim(username) <> '' AND char_length(username) <= 255),
    folder        text NOT NULL DEFAULT 'INBOX' CHECK (btrim(folder) <> '' AND char_length(folder) <= 255),
    poll_interval integer NOT NULL DEFAULT 60 CHECK (poll_interval BETWEEN 10 AND 86400),
    scope         uuid REFERENCES scopes (id),
    created_by text NOT NULL,
    updated_by text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    created_function_id text NOT NULL DEFAULT '',
    created_function    text NOT NULL DEFAULT '',
    created_scope_id    text NOT NULL DEFAULT '',
    created_scope       text NOT NULL DEFAULT '',
    updated_function_id text NOT NULL DEFAULT '',
    updated_function    text NOT NULL DEFAULT '',
    updated_scope_id    text NOT NULL DEFAULT '',
    updated_scope       text NOT NULL DEFAULT '',
    deleted_at timestamptz
);
CREATE UNIQUE INDEX imap_accounts_name_key ON imap_accounts (lower(name)) WHERE deleted_at IS NULL;

CREATE TRIGGER imap_accounts_meta BEFORE INSERT OR UPDATE ON imap_accounts
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER imap_accounts_audit AFTER INSERT OR UPDATE OR DELETE ON imap_accounts
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();

-- The accounts' passwords, AES-256-GCM encrypted with SECRET_ENCRYPTION_KEY
-- (key_id tells which key), apart from imap_accounts and without an audit
-- trigger, as audit_row_change records every column.
CREATE TABLE imap_account_secrets (
    account    uuid PRIMARY KEY REFERENCES imap_accounts (id),
    key_id     text NOT NULL CHECK (key_id <> ''),
    nonce      bytea NOT NULL,
    ciphertext bytea NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- How far the API got in each account's folder, written by the fetching
-- instance and not audited. last_uid is NULL until the first UID after
-- baseline_at is known; uidvalidity changing resets it. connected and
-- last_error are the account's connection as the fetching instance sees it.
CREATE TABLE imap_account_state (
    account         uuid PRIMARY KEY REFERENCES imap_accounts (id),
    folder          text NOT NULL,
    baseline_at     timestamptz NOT NULL DEFAULT now(),
    uidvalidity     bigint,
    last_uid        bigint,
    last_fetch_at   timestamptz,
    connected       boolean NOT NULL DEFAULT false,
    connected_since timestamptz,
    last_error      text NOT NULL DEFAULT ''
);

-- The email addresses of the user functions, unique (case-insensitively)
-- among the active ones and stored in lower case. Deleting a function
-- soft-deletes its addresses.
CREATE TABLE function_email_addresses (
    id       uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    function uuid NOT NULL REFERENCES user_functions (id),
    address  text NOT NULL CHECK (address = lower(address) AND address ~ '^[^@\s]+@[^@\s]+$'
                                  AND char_length(address) <= 254),
    created_by text NOT NULL,
    updated_by text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    created_function_id text NOT NULL DEFAULT '',
    created_function    text NOT NULL DEFAULT '',
    created_scope_id    text NOT NULL DEFAULT '',
    created_scope       text NOT NULL DEFAULT '',
    updated_function_id text NOT NULL DEFAULT '',
    updated_function    text NOT NULL DEFAULT '',
    updated_scope_id    text NOT NULL DEFAULT '',
    updated_scope       text NOT NULL DEFAULT '',
    deleted_at timestamptz
);
CREATE UNIQUE INDEX function_email_addresses_address_key
    ON function_email_addresses (lower(address)) WHERE deleted_at IS NULL;
CREATE INDEX function_email_addresses_function_idx ON function_email_addresses (function) WHERE deleted_at IS NULL;

CREATE TRIGGER function_email_addresses_meta BEFORE INSERT OR UPDATE ON function_email_addresses
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER function_email_addresses_audit AFTER INSERT OR UPDATE OR DELETE ON function_email_addresses
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();

-- Messages: a subject (empty for chat messages) and the sender's kind. An
-- email sender has no function: sender_address is its From address and
-- sender_function_name its From name ('' without one).
ALTER TABLE messages
    ADD COLUMN subject text NOT NULL DEFAULT '' CHECK (char_length(subject) <= 500),
    ADD COLUMN sender_kind text NOT NULL DEFAULT 'function' CHECK (sender_kind IN ('function', 'email')),
    ADD COLUMN sender_address text NOT NULL DEFAULT '' CHECK (char_length(sender_address) <= 254),
    ALTER COLUMN sender_function_id DROP NOT NULL,
    ADD CONSTRAINT messages_sender_check CHECK (
        (sender_kind = 'function' AND sender_function_id IS NOT NULL AND sender_address = '')
        OR (sender_kind = 'email' AND sender_function_id IS NULL AND sender_address <> ''));

-- The attachments of a message, written with it and never changed; their
-- contents are in the blob store by digest, like log files. The message's
-- meta and audit entry cover them.
CREATE TABLE message_files (
    id           uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    message      uuid NOT NULL REFERENCES messages (id),
    position     smallint NOT NULL CHECK (position >= 0),
    filename     text NOT NULL CHECK (char_length(filename) <= 255),
    content_type text NOT NULL,
    digest       text NOT NULL CHECK (digest ~ '^[0-9a-f]{64}$'),
    size         bigint NOT NULL CHECK (size >= 0),
    UNIQUE (message, position)
);

-- Every mail fetched from an account, with its raw .eml in the blob store
-- (raw_digest, NULL for a mail too large to fetch), the outcome and the
-- message it became. A failed or unmatched mail can be retried from the
-- stored .eml.
CREATE TABLE inbound_emails (
    id                uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    account           uuid NOT NULL REFERENCES imap_accounts (id),
    message_id_header text NOT NULL DEFAULT '',
    from_address      text NOT NULL DEFAULT '',
    from_name         text NOT NULL DEFAULT '',
    to_addresses      text[] NOT NULL DEFAULT '{}',
    cc_addresses      text[] NOT NULL DEFAULT '{}',
    subject           text NOT NULL DEFAULT '',
    sent_at           timestamptz,
    raw_digest        text CHECK (raw_digest ~ '^[0-9a-f]{64}$'),
    size              bigint NOT NULL CHECK (size >= 0),
    status            text NOT NULL CHECK (status IN ('imported', 'partial', 'unmatched', 'failed', 'too_large')),
    reason            text NOT NULL DEFAULT '',
    imap_uid          bigint NOT NULL,
    imap_uidvalidity  bigint NOT NULL,
    message           uuid REFERENCES messages (id),
    created_by text NOT NULL,
    updated_by text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    created_function_id text NOT NULL DEFAULT '',
    created_function    text NOT NULL DEFAULT '',
    created_scope_id    text NOT NULL DEFAULT '',
    created_scope       text NOT NULL DEFAULT '',
    updated_function_id text NOT NULL DEFAULT '',
    updated_function    text NOT NULL DEFAULT '',
    updated_scope_id    text NOT NULL DEFAULT '',
    updated_scope       text NOT NULL DEFAULT '',
    deleted_at timestamptz,
    CHECK ((status IN ('imported', 'partial')) = (message IS NOT NULL)),
    CHECK ((status = 'too_large') = (raw_digest IS NULL))
);
-- A mail is logged once per account, folder generation and UID, so a mail
-- fetched again after a crash is recognised.
CREATE UNIQUE INDEX inbound_emails_uid_key
    ON inbound_emails (account, imap_uidvalidity, imap_uid) WHERE deleted_at IS NULL;
CREATE INDEX inbound_emails_account_idx ON inbound_emails (account, id DESC) WHERE deleted_at IS NULL;
CREATE INDEX inbound_emails_message_idx ON inbound_emails (message) WHERE message IS NOT NULL;

CREATE TRIGGER inbound_emails_meta BEFORE INSERT OR UPDATE ON inbound_emails
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER inbound_emails_audit AFTER INSERT OR UPDATE OR DELETE ON inbound_emails
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();

-- +goose Down
DROP TABLE inbound_emails;
DROP TABLE message_files;
ALTER TABLE messages
    DROP CONSTRAINT messages_sender_check,
    DROP COLUMN sender_address, DROP COLUMN sender_kind, DROP COLUMN subject;
-- sender_function_id stays nullable: messages from email cannot be deleted
-- (message_receiver_guard), so NOT NULL could not be restored.
DROP TABLE function_email_addresses;
DROP TABLE imap_account_state;
DROP TABLE imap_account_secrets;
DROP TABLE imap_accounts;
