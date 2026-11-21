-- +goose Up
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

-- +goose Down
DROP TABLE message_files;
