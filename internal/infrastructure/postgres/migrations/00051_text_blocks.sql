-- +goose Up
-- Text blocks: admin defined texts the logbook's /block command inserts into
-- an entry, e.g. "Unit arrived on scene". A block may name a logbook type the
-- form then selects. Names are unique among the active blocks.
CREATE TABLE text_blocks (
    id           uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    name         text NOT NULL CHECK (btrim(name) <> '' AND char_length(name) <= 200),
    text         text NOT NULL CHECK (btrim(text) <> '' AND char_length(text) <= 10000),
    logbook_type uuid REFERENCES logbook_types (id),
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
CREATE UNIQUE INDEX text_blocks_name_key ON text_blocks (lower(name)) WHERE deleted_at IS NULL;

CREATE TRIGGER text_blocks_meta BEFORE INSERT OR UPDATE ON text_blocks
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER text_blocks_audit AFTER INSERT OR UPDATE OR DELETE ON text_blocks
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();

-- +goose Down
DROP TABLE text_blocks;
