-- +goose Up
-- The instances of the stack the SPA can connect to: the cloud and its
-- read-only caches. server_id and public_key identify the API of an instance
-- to the others: only enabled ones with both get the replicated data.
CREATE TABLE instances (
    id               uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    name             text NOT NULL CHECK (btrim(name) <> ''),
    kind             text NOT NULL CHECK (kind IN ('cloud', 'cache')),
    server_id        uuid,
    public_key       text NOT NULL DEFAULT '',
    api_url          text NOT NULL CHECK (api_url <> ''),
    mtls_api_url     text NOT NULL DEFAULT '',
    address_url      text NOT NULL DEFAULT '',
    mtls_address_url text NOT NULL DEFAULT '',
    tiles_url        text NOT NULL DEFAULT '',
    mtls_tiles_url   text NOT NULL DEFAULT '',
    enabled          boolean NOT NULL DEFAULT true,
    created_by    text NOT NULL,
    updated_by    text NOT NULL,
    created_by_id uuid REFERENCES users (id),
    updated_by_id uuid REFERENCES users (id),
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_at    timestamptz NOT NULL DEFAULT now(),
    created_function_id uuid REFERENCES user_functions (id),
    created_function    text NOT NULL DEFAULT '',
    created_scope_id    uuid REFERENCES scopes (id),
    created_scope       text NOT NULL DEFAULT '',
    updated_function_id uuid REFERENCES user_functions (id),
    updated_function    text NOT NULL DEFAULT '',
    updated_scope_id    uuid REFERENCES scopes (id),
    updated_scope       text NOT NULL DEFAULT '',
    deleted_at    timestamptz,
    CONSTRAINT instances_identity_check CHECK ((server_id IS NULL) = (public_key = ''))
);
CREATE UNIQUE INDEX instances_name_key ON instances (lower(name)) WHERE deleted_at IS NULL;
CREATE UNIQUE INDEX instances_server_id_key ON instances (server_id) WHERE deleted_at IS NULL;

CREATE TRIGGER instances_meta BEFORE INSERT OR UPDATE ON instances
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER instances_audit AFTER INSERT OR UPDATE OR DELETE ON instances
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();

-- +goose Down
DROP TABLE instances;
