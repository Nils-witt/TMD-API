-- +goose Up
-- The worker inbox: what happened for the workers to handle, such as a
-- change starting workflows. A row is written in the transaction making the
-- change, handed to a worker by its id over Redis, claimed by the worker
-- that handles it (claimed_until, renewed while it runs) and deleted once
-- handled. A row whose handling failed is kept as failed. It is a queue, not
-- an entity: rows are deleted, not soft-deleted, and not audited.
CREATE TABLE worker_inbox (
    id            uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    -- The order rows were written in: ids made in the same millisecond do
    -- not sort in it.
    seq           bigint GENERATED ALWAYS AS IDENTITY UNIQUE,
    kind          text NOT NULL CHECK (btrim(kind) <> ''),
    payload       jsonb NOT NULL CHECK (jsonb_typeof(payload) = 'object'),
    -- Who made the change, and the workflow cascade depth it was made at.
    actor         text NOT NULL,
    depth         integer NOT NULL DEFAULT 0 CHECK (depth >= 0),
    -- Rows with the same order_key are handled one after the other.
    order_key     text,
    -- A second row with the same dedup_key is not written.
    dedup_key     text UNIQUE,
    status        text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'claimed', 'failed')),
    claimed_by    text NOT NULL DEFAULT '',
    claimed_until timestamptz,
    attempts      integer NOT NULL DEFAULT 0,
    created_at    timestamptz NOT NULL DEFAULT now(),
    failed_at     timestamptz,
    error         text NOT NULL DEFAULT '',
    CHECK ((status = 'claimed') = (claimed_until IS NOT NULL)),
    CHECK ((status = 'failed') = (failed_at IS NOT NULL))
);
-- The outstanding rows, oldest first, for the workers' scans.
CREATE INDEX worker_inbox_outstanding_idx ON worker_inbox (id) WHERE status <> 'failed';
-- The rows of an order key not yet handled.
CREATE INDEX worker_inbox_order_idx ON worker_inbox (order_key, seq) WHERE status <> 'failed' AND order_key IS NOT NULL;
-- The failed rows, for the admins and the retention.
CREATE INDEX worker_inbox_failed_idx ON worker_inbox (failed_at) WHERE status = 'failed';

-- A run of a row: one workflow it started. Planned when the row is first
-- claimed, so a row handled again runs the workflows it matched then, less
-- those that succeeded.
CREATE TABLE worker_inbox_runs (
    inbox_id    uuid NOT NULL REFERENCES worker_inbox (id) ON DELETE CASCADE,
    target      text NOT NULL,
    status      text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'succeeded', 'failed')),
    steps       jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(steps) = 'array'),
    error       text NOT NULL DEFAULT '',
    started_at  timestamptz,
    finished_at timestamptz,
    PRIMARY KEY (inbox_id, target)
);

-- The transaction of each audit entry and the order it was written in, so a
-- transaction finds the changes it made, in order, and writes their inbox
-- rows before it commits. Entries written before this migration have
-- neither. Only defaults are set: the table is not rewritten.
CREATE SEQUENCE audit_log_tx_seq;
ALTER TABLE audit_log ADD COLUMN tx_id xid8, ADD COLUMN tx_seq bigint;
ALTER TABLE audit_log ALTER COLUMN tx_id SET DEFAULT pg_current_xact_id(),
    ALTER COLUMN tx_seq SET DEFAULT nextval('audit_log_tx_seq');
CREATE INDEX audit_log_tx_idx ON audit_log (tx_id) WHERE tx_id IS NOT NULL;

-- +goose Down
DROP INDEX audit_log_tx_idx;
ALTER TABLE audit_log DROP COLUMN tx_id, DROP COLUMN tx_seq;
DROP SEQUENCE audit_log_tx_seq;
DROP TABLE worker_inbox_runs;
DROP TABLE worker_inbox;
