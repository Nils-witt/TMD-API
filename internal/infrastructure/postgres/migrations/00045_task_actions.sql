-- +goose Up
-- Action tasks: a task a workflow gives an action (see domain.TaskAction),
-- executed once from the task. action is {"kind": ..., "params": {...}}
-- without secret values; action_run is the last run of it. A task with an
-- action is done only by a successful run.
ALTER TABLE tasks
    ADD COLUMN action     jsonb CHECK (action IS NULL OR (jsonb_typeof(action) = 'object' AND action ? 'kind')),
    ADD COLUMN action_run jsonb CHECK (action_run IS NULL OR action IS NOT NULL),
    ADD CONSTRAINT tasks_action_done CHECK (action IS NULL OR done_at IS NULL OR action_run->>'status' = 'succeeded');

-- The secret values of task actions (e.g. an Authorization header), apart
-- from tasks so that they reach neither the audit log nor the API.
CREATE TABLE task_action_secrets (
    task    uuid PRIMARY KEY REFERENCES tasks (id) ON DELETE CASCADE,
    secrets jsonb NOT NULL CHECK (jsonb_typeof(secrets) = 'object')
);

-- task_action_final keeps the action of a task as created, and a task whose
-- action ran successfully done for good. A second line of defense behind
-- the use case.
-- +goose StatementBegin
CREATE FUNCTION task_action_final() RETURNS trigger
LANGUAGE plpgsql AS $$
BEGIN
    IF NEW.action IS DISTINCT FROM OLD.action THEN
        RAISE EXCEPTION 'the action of a task cannot change' USING ERRCODE = 'check_violation';
    END IF;
    IF OLD.action_run->>'status' = 'succeeded' AND (NEW.action_run IS DISTINCT FROM OLD.action_run
        OR NEW.done_at IS DISTINCT FROM OLD.done_at OR NEW.done_by IS DISTINCT FROM OLD.done_by) THEN
        RAISE EXCEPTION 'an executed task action cannot be undone' USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END
$$;
-- +goose StatementEnd

CREATE TRIGGER tasks_action_final BEFORE UPDATE ON tasks
    FOR EACH ROW EXECUTE FUNCTION task_action_final();

-- +goose Down
DROP TRIGGER tasks_action_final ON tasks;
DROP FUNCTION task_action_final();
DROP TABLE task_action_secrets;
ALTER TABLE tasks DROP CONSTRAINT tasks_action_done, DROP COLUMN action_run, DROP COLUMN action;
