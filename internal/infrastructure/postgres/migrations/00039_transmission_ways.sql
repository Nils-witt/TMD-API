-- +goose Up
-- How a message was transmitted besides the chat (e.g. by Tetra radio): a
-- catalog managed by admins, seeded with the common ways. A message's way is
-- optional and, like its text, never changes; deleting a way is soft, so
-- messages keep showing its name.
CREATE TABLE transmission_ways (
    id   uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    name text NOT NULL CHECK (btrim(name) <> ''),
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
CREATE UNIQUE INDEX transmission_ways_name_key ON transmission_ways (lower(name)) WHERE deleted_at IS NULL;

CREATE TRIGGER transmission_ways_meta BEFORE INSERT OR UPDATE ON transmission_ways
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER transmission_ways_audit AFTER INSERT OR UPDATE OR DELETE ON transmission_ways
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();

-- messages_immutable keeps the column unchanged, as it lists only the tags
-- as mutable.
ALTER TABLE messages ADD COLUMN transmission_way uuid REFERENCES transmission_ways (id);

-- The default ways, recorded as created by "migration".
SELECT set_config('app.actor', 'migration', true);
INSERT INTO transmission_ways (name) VALUES ('Tetra'), ('Email'), ('Melder');

-- +goose Down
ALTER TABLE messages DROP COLUMN transmission_way;
DROP TABLE transmission_ways;
