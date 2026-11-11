-- +goose Up
-- Workflows: no-code rules the API runs on its own when their trigger
-- happens (see domain.Workflow). graph is {"nodes": [...], "edges": [...]},
-- validated by the application. Names are unique case-insensitively among
-- active rows.
CREATE TABLE workflows (
    id         uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    name       text NOT NULL CHECK (btrim(name) <> ''),
    enabled    boolean NOT NULL DEFAULT true,
    graph      jsonb NOT NULL CHECK (jsonb_typeof(graph) = 'object'),
    created_by text NOT NULL,
    updated_by text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    deleted_at timestamptz
);
CREATE UNIQUE INDEX workflows_name_key ON workflows (lower(name)) WHERE deleted_at IS NULL;

CREATE TRIGGER workflows_meta BEFORE INSERT OR UPDATE ON workflows
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER workflows_audit AFTER INSERT OR UPDATE OR DELETE ON workflows
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();

-- workflow_cursor is the workflow engine's state, not an entity: the last
-- audit_log row it turned into events, so a restart neither misses nor
-- repeats a change. A single row, keyed by the constant true.
CREATE TABLE workflow_cursor (
    singleton     boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    last_audit_id uuid NOT NULL
);

-- The workflow engine reads the audit log in id order by entity type.
CREATE INDEX audit_log_type_id_idx ON audit_log (entity_type, id);

-- +goose Down
DROP INDEX audit_log_type_id_idx;
DROP TABLE workflow_cursor;
DROP TABLE workflows;
