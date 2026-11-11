-- +goose Up
-- A log file can be pinned to its mission, shown first by every user. The pin
-- is the only change of a log file besides its revocation, so log_immutable
-- lets pinned_at and pinned_by change.
ALTER TABLE log_files
    ADD COLUMN pinned_at timestamptz,
    ADD COLUMN pinned_by text,
    ADD CHECK ((pinned_at IS NULL) = (pinned_by IS NULL));

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION log_immutable() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    mutable constant text[] := ARRAY['revoke_reason', 'revoked_by', 'deleted_at', 'pinned_at', 'pinned_by',
                                     'created_at', 'created_by', 'updated_at', 'updated_by'];
BEGIN
    IF OLD.deleted_at IS NOT NULL THEN
        RAISE EXCEPTION '% % is revoked', TG_TABLE_NAME, OLD.id USING ERRCODE = 'check_violation';
    END IF;
    IF (to_jsonb(NEW) - mutable) IS DISTINCT FROM (to_jsonb(OLD) - mutable) THEN
        RAISE EXCEPTION '% rows are immutable', TG_TABLE_NAME USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION log_immutable() RETURNS trigger
LANGUAGE plpgsql AS $$
DECLARE
    mutable constant text[] := ARRAY['revoke_reason', 'revoked_by', 'deleted_at',
                                     'created_at', 'created_by', 'updated_at', 'updated_by'];
BEGIN
    IF OLD.deleted_at IS NOT NULL THEN
        RAISE EXCEPTION '% % is revoked', TG_TABLE_NAME, OLD.id USING ERRCODE = 'check_violation';
    END IF;
    IF (to_jsonb(NEW) - mutable) IS DISTINCT FROM (to_jsonb(OLD) - mutable) THEN
        RAISE EXCEPTION '% rows are immutable', TG_TABLE_NAME USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd
ALTER TABLE log_files DROP COLUMN pinned_at, DROP COLUMN pinned_by;
