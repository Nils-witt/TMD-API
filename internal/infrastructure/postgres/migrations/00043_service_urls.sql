-- +goose Up
-- The origins of the services the SPA calls itself, set by the admin group:
-- address-serv (address suggestions) and the tile server (map overlays), each
-- for OIDC sessions and behind the mTLS proxy. Empty is not configured. A
-- single active row, created on the first change.
CREATE TABLE service_urls (
    id               uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    address_url      text NOT NULL DEFAULT '',
    mtls_address_url text NOT NULL DEFAULT '',
    tiles_url        text NOT NULL DEFAULT '',
    mtls_tiles_url   text NOT NULL DEFAULT '',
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
CREATE UNIQUE INDEX service_urls_singleton_key ON service_urls ((true)) WHERE deleted_at IS NULL;

CREATE TRIGGER service_urls_meta BEFORE INSERT OR UPDATE ON service_urls
    FOR EACH ROW EXECUTE FUNCTION entity_meta();
CREATE TRIGGER service_urls_audit AFTER INSERT OR UPDATE OR DELETE ON service_urls
    FOR EACH ROW EXECUTE FUNCTION audit_row_change();

-- +goose Down
DROP TABLE service_urls;
