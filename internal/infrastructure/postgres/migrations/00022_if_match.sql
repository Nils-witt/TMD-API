-- +goose Up
-- entity_meta additionally enforces the optimistic concurrency precondition
-- of the transaction (If-Match), set by writers as
--   SELECT set_config('app.if_match', '<entity id> <updated_at>[,<updated_at>...]', true);
-- with the timestamps in RFC 3339 at millisecond precision. An update of the
-- row with that id fails with SQLSTATE UG412 unless its updated_at, truncated
-- to milliseconds, is one of them. A row already changed by the transaction
-- itself (updated_at = now()) passes, so a writer may update it repeatedly.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION entity_meta() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    meta constant text[] := ARRAY['created_at', 'created_by', 'updated_at', 'updated_by'];
    actor text := audit_actor();
    if_match text;
BEGIN
    IF TG_OP = 'INSERT' THEN
        NEW.created_by := actor;
        NEW.created_at := now();
        NEW.updated_by := actor;
        NEW.updated_at := now();
        RETURN NEW;
    END IF;
    if_match := current_setting('app.if_match', true);
    IF if_match IS NOT NULL AND if_match <> '' AND OLD.updated_at <> now() THEN
        IF to_jsonb(OLD) ->> 'id' = split_part(if_match, ' ', 1) THEN
            IF NOT (date_trunc('milliseconds', OLD.updated_at)
                    = ANY (string_to_array(split_part(if_match, ' ', 2), ',')::timestamptz[])) THEN
                RAISE EXCEPTION 'precondition failed: % % was changed', TG_TABLE_NAME, to_jsonb(OLD) ->> 'id'
                    USING ERRCODE = 'UG412';
            END IF;
        END IF;
    END IF;
    NEW.created_by := OLD.created_by;
    NEW.created_at := OLD.created_at;
    IF (to_jsonb(NEW) - meta) IS DISTINCT FROM (to_jsonb(OLD) - meta) THEN
        NEW.updated_by := actor;
        NEW.updated_at := now();
    ELSE
        NEW.updated_by := OLD.updated_by;
        NEW.updated_at := OLD.updated_at;
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION entity_meta() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    meta constant text[] := ARRAY['created_at', 'created_by', 'updated_at', 'updated_by'];
    actor text := audit_actor();
BEGIN
    IF TG_OP = 'INSERT' THEN
        NEW.created_by := actor;
        NEW.created_at := now();
        NEW.updated_by := actor;
        NEW.updated_at := now();
        RETURN NEW;
    END IF;
    NEW.created_by := OLD.created_by;
    NEW.created_at := OLD.created_at;
    IF (to_jsonb(NEW) - meta) IS DISTINCT FROM (to_jsonb(OLD) - meta) THEN
        NEW.updated_by := actor;
        NEW.updated_at := now();
    ELSE
        NEW.updated_by := OLD.updated_by;
        NEW.updated_at := OLD.updated_at;
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd
