-- +goose Up
-- audit_notify announces every audited change on the entity_changes channel,
-- with the entity type (table name) as payload. PostgreSQL delivers it on
-- commit and folds identical payloads of one transaction into one, so a bulk
-- write announces each type once. The API's event stream (/api/v1/events)
-- forwards the types to the SPA, which reloads what it shows.
-- +goose StatementBegin
CREATE FUNCTION audit_notify() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    PERFORM pg_notify('entity_changes', NEW.entity_type);
    RETURN NULL;
END
$$;
-- +goose StatementEnd

CREATE TRIGGER audit_log_notify AFTER INSERT ON audit_log
    FOR EACH ROW EXECUTE FUNCTION audit_notify();

-- +goose Down
DROP TRIGGER audit_log_notify ON audit_log;
DROP FUNCTION audit_notify();
