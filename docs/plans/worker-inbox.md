# Plan: Workflows via a worker inbox

Status: draft · 2026-12-04

## Goal

Replace the in-server workflow engine, which polls the audit log with a
cursor and holds unit status changes only in memory, with a durable inbox:

1. Every change that may start a workflow writes an **inbox row** in the same
   transaction as the change. The row gets a UUIDv7.
2. After commit, the writer publishes the UUID to a **Redis Stream**.
3. A separate **worker** (`cmd/worker`) reads the UUID, fetches the row from
   Postgres, **acknowledges** (claims) it and runs the matching workflows.
4. When every workflow run succeeds, the row is **deleted**. If any run fails,
   the row is kept, marked `failed` and not retried.
5. The worker **scans at intervals** for stale rows: rows never claimed (the
   Redis message was lost) and rows whose claim expired (the worker crashed).
   On **startup** it processes every row that is outstanding.

## Decisions (from the Q&A)

| Topic | Decision |
| --- | --- |
| Worker location | A separate binary, `cmd/worker`, that reads Postgres directly through usecase ports (no HTTP). |
| Write path | Transactional outbox: the inbox row is inserted inside the `writeTx` that makes the change, and the UUID is published after commit. |
| Granularity | One row per event. The worker records one **run** per matched workflow in a child table. A re-run skips workflows that already succeeded. |
| Failures | No automatic retry. The row stays `failed` with the error per run. |
| Transport | A Redis Stream with a consumer group, and **many workers**. Postgres is the source of truth: the claim is an atomic `UPDATE`. |
| Scope | Entity changes, unit FMS status changes, and a generic `kind` + JSONB payload so the inbox can serve more than workflows. |
| Payload | A snapshot at trigger time: kind, entity IDs and the transition (for example from/to status) as JSONB. The worker reloads the entities and uses the stored transition. A deleted entity means the run is skipped. |
| Crash mid-run | After the claim expires, the row is claimable again and only workflows without a succeeded run are re-run. |
| Entity rules | `worker_inbox` and its runs table are a technical queue: hard delete, no `deleted_at`, no audit-log wiring. They are listed in `plainTables` in `integrity.go`. |
| Task due | Goes through the inbox: a due scanner in the worker, under a lease, writes `workflow.task_due` rows. |
| Cut-over | Hard switch with no coordination. A gap during the rolling update is accepted. |
| Retention | Failed rows and their runs are purged 7 days after `failed_at` (configurable). |
| Admin API | Part of this work: list, dismiss and retry failed rows. |

## Schema (migration `00046_worker_inbox.sql`)

```sql
CREATE TABLE worker_inbox (
    id            uuid PRIMARY KEY DEFAULT gen_uuid_v7(),
    kind          text        NOT NULL,           -- e.g. 'workflow.mission_status_changed'
    payload       jsonb       NOT NULL,           -- snapshot (IDs + transition)
    actor         text        NOT NULL,           -- who caused it (audit_actor())
    depth         int         NOT NULL DEFAULT 0, -- workflow cascade depth
    order_key     text,                           -- serialises rows of one subject (mission/unit id)
    dedup_key     text UNIQUE,                    -- optional idempotency key (FMS feed)
    status        text        NOT NULL DEFAULT 'pending'
                  CHECK (status IN ('pending','claimed','failed')),
    claimed_by    text,
    claimed_until timestamptz,
    attempts      int         NOT NULL DEFAULT 0,
    created_at    timestamptz NOT NULL DEFAULT now(),
    failed_at     timestamptz,
    error         text
);
CREATE INDEX worker_inbox_outstanding ON worker_inbox (created_at) WHERE status <> 'failed';
CREATE INDEX worker_inbox_order ON worker_inbox (order_key, id) WHERE status <> 'failed';

CREATE TABLE worker_inbox_runs (
    inbox_id    uuid NOT NULL REFERENCES worker_inbox(id) ON DELETE CASCADE,
    target      text NOT NULL,  -- workflow id for workflow kinds
    status      text NOT NULL CHECK (status IN ('pending','succeeded','failed')),
    steps       jsonb,          -- per-node results/errors for diagnosis
    error       text,
    started_at  timestamptz,
    finished_at timestamptz,
    PRIMARY KEY (inbox_id, target)
);
```

A later migration (step 7) drops `workflow_cursor` and removes it from
`plainTables`.

**Ordering.** Today one engine handles events strictly in order. With many
workers, two events of one mission, for example `draft→open` and
`open→closed`, could run concurrently or in reverse. The claim therefore only
takes a row if no older outstanding row with the same `order_key` exists.
Failed rows do not block. Rows without an `order_key` run freely.

## Architecture

### Domain (`internal/domain`)

- `InboxEvent{Kind, Payload, OrderKey, DedupKey}` and typed payloads per
  workflow trigger: `MissionCreatedPayload`, `MissionStatusPayload{MissionID, From, To}`,
  `TaskPayload{TaskID, Kind}`, `UnitAssignmentPayload`, `LastUnitReleasedPayload`,
  `PatientPayload{Kind, PatientID, MissionID}` and `UnitStatusPayload{UnitID, From, To, At, Request}`.
- Pure functions that derive the events from a change, replacing the
  `*TriggerOf(AuditEntry)` helpers:
  `MissionEvents(before *Mission, after Mission) []InboxEvent`,
  `TaskEvents(before *Task, after Task)`, and so on. Unit tests carry over from
  the existing `audittriggers_test.go` cases.
- A cascade depth in context: `WithWorkflowDepth(ctx, n)` / `WorkflowDepthFrom(ctx)`.
  The worker sets it when it acts, and the writer copies it into `depth`. This
  **replaces the Redis cause state** (`WorkflowEngineState.SetCause/Cause`).
- Patient "linked by itself" skip: the writer stores `actor`. The worker skips
  the workflow named in a `workflow:<name>` actor for `patient_linked`, as today.

### Usecase ports (`internal/usecase`)

```go
// InboxPublisher hands committed inbox ids to the workers.
type InboxPublisher interface { Publish(ctx context.Context, ids ...string) error }

// InboxStore is the worker's view of the inbox.
type InboxStore interface {
    Insert(ctx context.Context, ev domain.InboxEvent) (id string, inserted bool, err error) // non-tx writers (FMS feed)
    Claim(ctx context.Context, id, worker string, lease time.Duration) (domain.InboxRow, bool, error)
    Extend(ctx context.Context, id, worker string, lease time.Duration) error
    Runs(ctx context.Context, id string) ([]domain.InboxRun, error)
    PlanRuns(ctx context.Context, id string, targets []string) error       // insert pending runs once
    FinishRun(ctx context.Context, id, target string, r domain.InboxRunResult) error
    Complete(ctx context.Context, id string) error                         // delete
    Fail(ctx context.Context, id, reason string) error                     // status=failed
    Outstanding(ctx context.Context, olderThan time.Time, limit int) ([]string, error)
}
```

`Claim` is a single statement:

```sql
UPDATE worker_inbox i SET status='claimed', claimed_by=$2,
       claimed_until=now()+$3, attempts=attempts+1
 WHERE i.id=$1
   AND (i.status='pending' OR (i.status='claimed' AND i.claimed_until < now()))
   AND NOT EXISTS (SELECT 1 FROM worker_inbox o
                    WHERE o.order_key = i.order_key AND o.id < i.id AND o.status <> 'failed')
RETURNING ...
```

### Write side (`internal/infrastructure/postgres`)

Every audited write already goes through `writeTx`, and the audit triggers
record each change in `audit_log` within that same transaction. So the inbox
rows come from the transaction's own audit entries, in one place, instead of
code in each repository:

- `audit_log` gets a `tx_id xid8` column, defaulting to
  `pg_current_xact_id()`, with an index.
- After `fn(tx)` succeeds and before commit, `writeTx` reads the audit entries
  of the four workflow tables where `tx_id = pg_current_xact_id_if_assigned()`.
  It turns them into events with the existing `domain.*TriggerOf` rules plus a
  few in-tx lookups (a task's or link's mission, whether a mission still has
  active units), and inserts the inbox rows. `actor` is the transaction's
  actor; `depth` comes from the context (`domain.WorkflowDepthFrom`).
- Every write path is covered: the missions, tasks, mission-units, patients
  and transports repositories, and the `release_mission_units` DB trigger.
- **Last released** is decided in-tx: a mission whose assignments were
  released in the transaction and that has no active unit left emits one
  event, for the assignment released last. Closing a mission releases all its
  units in one transaction and emits exactly one event.
- After `BeginFunc` commits, `writeTx` hands the new ids to the pool's
  `InboxPublisher` (`postgres.SetInboxPublisher(pool, p)`, wired in each
  main). A publish error is logged, not returned: the change is committed,
  and the stale scan picks the row up.

### FMS status (API side)

Every API instance already runs a `usecase.UnitFeed`. A new
`UnitStatusInbox` subscriber writes one inbox row per status change, with
`dedup_key = 'fms:<unit>:<reported_at>:<status>'`, so the N instances that see
the same change produce one row. It publishes only when `inserted`.
`order_key` is the unit id. The event is no longer lost while no worker runs;
it is lost only while no API instance runs.

### Transport (`internal/infrastructure/rediscluster/inboxstream.go`)

- `Publish`: `XADD <prefix>worker-inbox MAXLEN ~ 10000 * id <uuid>`.
- `Consume(ctx, group, consumer) <-chan string`: `XGROUP CREATE … MKSTREAM`
  (ignore BUSYGROUP), then `XREADGROUP BLOCK 5s COUNT 16`. The worker `XACK`s
  right after its claim attempt, whatever the outcome. Postgres decides who
  runs the row, so Redis needs no pending-entry recovery (no `XAUTOCLAIM`).

### Worker (`internal/usecase/inboxworker.go` + `cmd/worker`)

`InboxWorker` replaces `WorkflowEngine.Run/Scan/handleEntry`. It keeps the
runner, `runWorkflow` and the cascade limit.

```
Run(ctx):
  startup: drain Outstanding(now) in batches     // "rows at startup are run"
  loop:
    id from stream          -> process(id)
    every StaleInterval     -> for id in Outstanding(now - StaleAge): process(id)

process(id):
  row, ok := Claim(id, me, ClaimTTL); if !ok return   // someone else has it / order-blocked
  heartbeat: Extend every ClaimTTL/3 while running
  handler := handlers[row.Kind]                         // generic: kind -> handler
  handler.Handle(ctx, row) // workflow handler below
  all runs succeeded -> Complete(id) | any failed -> Fail(id)
```

Workflow handler:

1. Decode the payload and reload the entities. If an entity is gone, call
   `Complete` with no runs. The unit comes from the worker's own
   units-server client.
2. On first claim, match the enabled workflows and call `PlanRuns`. The set is
   fixed, so later workflow edits do not change what a re-run does.
3. For each run not yet `succeeded`: if `depth >= maxWorkflowCascade`, record
   the run as failed with "cascade stopped"; otherwise call `w.Run(...)` with
   the context carrying `depth+1` and the actor `workflow:<name>`, then
   `FinishRun`.

Concurrency: `Workers` goroutines (configurable, default 4) consume the
stream. Ordering is enforced by the claim, not by Redis.

**Task due** goes through the inbox. A `DueScanner` runs in the worker under
the lease `LeaseWorkflowDue`, which replaces `LeaseWorkflowEngine`. It keeps
today's `HandleDue` timing: `DueTasks`, `NextDue`, `DueChecked` in Redis and
the one-minute catch-up. Instead of running the workflows itself, it inserts
one `workflow.task_due` row per due task, with
`payload = {TaskID, ScheduledAt}`, `order_key = <mission id>` and
`dedup_key = 'due:<task>:<scheduled_at>'`, and publishes the ids it inserted.
The dedup key makes an overlap at lease handover harmless, and a rescheduled
task can still become due again. The handler reloads the task and skips the
run if the task is done, archived, rescheduled (`scheduled_at` changed) or its
mission is closed.

**Retention.** The interval scan also runs
`DELETE FROM worker_inbox WHERE status='failed' AND failed_at < now() - $retention`,
with `WORKER_FAILED_RETENTION` defaulting to 7 days. The runs go with the row
through `ON DELETE CASCADE`. Any worker may run it, since the delete is
idempotent.

### `cmd/worker`

- Config: `DATABASE_URL`, `REDIS_URL`, `KEY_PREFIX`, `INSTANCE_ID`, the
  units-server URL and token (for alarms and unit lookups),
  `WORKER_CONCURRENCY`, `WORKER_CLAIM_TTL` (default 60s),
  `WORKER_STALE_INTERVAL` (30s), `WORKER_STALE_AGE` (30s) and
  `WORKER_FAILED_RETENTION` (168h). Reuse
  `internal/config` with a worker subset.
- On start, verify the schema with `integrity.go` without migrating: the API
  server owns migrations. Refuse to start on drift.
- Wire the `WorkflowServices` use cases: missions, logbook, tasks, mission
  units, patients and unit alarms. **CLAUDE.md says wiring lives only in
  `cmd/server/main.go`.** The worker needs only a handful of use cases, so it
  wires them itself in `cmd/worker` (no shared `internal/app` package).
  CLAUDE.md is updated to name `cmd/worker` as the second composition root.
- Health: a `/server`-style `healthcheck` subcommand, plus `/healthz` and
  `/metrics` on a small HTTP port.
- Dockerfile: build both binaries into the image, or use a second target.
  Add a `worker` service to `compose.yaml` and the `deploy/` manifests.

### Remove from the API server

- `WorkflowEngine.Scan`, the audit-cursor methods of `WorkflowEngineStore`
  (`Cursor`, `InitCursor`, `AdvanceCursor`, `LatestAuditID`, `AuditAfter`),
  `ErrWorkflowCursorMoved`, the `workflow_cursor` table and the
  `ChangeFeed` subscription for workflows.
- `WorkflowEngineState.SetCause/Cause` and their Redis keys. `DueChecked` and
  `SetDueChecked` stay, for the due scanner.
- `startWorkflowEngine` in `wiring.go`. `LeaseWorkflowEngine` becomes
  `LeaseWorkflowDue` in the leases metric list and `GET /api/v1/cluster`,
  which read the holders from Redis and so show the worker holding it.
- `audit_log_type_id_idx` stays: the audit log API filters by entity type
  with it.

### Observability

Gauges: `worker_inbox_outstanding`, `worker_inbox_failed` and
`worker_inbox_oldest_seconds`. Counters: runs by workflow and result, claims
lost, publishes failed. Use structured logs as today (`workflow`, `name`,
`trigger`, `depth`, `mission`, `inbox_id`).

### Admin API

Failed rows are not retried automatically, so admins need to see and act on
them. The routes go in the `/api` group in `router.go`, next to the
workflows and with their permissions (`workflows.view` reads,
`workflows.manage` dismisses and retries), and are documented in
`openapi.yaml.tmpl`:

- `GET /api/v1/worker-inbox?status=failed|pending|claimed&kind=…&before=…&limit=…`:
  rows newest first, keyset-paginated by id, each with its runs (target, workflow
  name, status, error, steps, times). Timestamps are RFC 3339 in UTC with
  millisecond precision.
- `GET /api/v1/worker-inbox/{id}`: one row with its runs, or 404.
- `DELETE /api/v1/worker-inbox/{id}`: dismiss a failed row. Returns 409 if the
  row is not `failed`, because a pending or claimed row belongs to the workers.
- `POST /api/v1/worker-inbox/{id}/retry`: on a failed row, set
  `status='pending'`, clear `claimed_*`, `failed_at` and `error`, reset its
  `failed` runs to `pending` (succeeded runs stay), and publish the id. Returns
  409 if the row is not `failed`. The planned workflow set is kept, so a
  workflow deleted since then is recorded as failed with "workflow gone".

A `WorkerInboxService` usecase validates the input; the routes check the
permissions. A separate `InboxAdminStore` port (implemented by the inbox
repository) has `List`, `Get`, `Dismiss` and `Retry`, the last two as
conditional `UPDATE`/`DELETE … WHERE status='failed'`. `Retry` returns the
row as reset, since a worker may delete it before the caller reads it.
Handler tests go in `internal/delivery/http`.

## Delivery semantics

- **At-least-once per workflow.** A crash between a workflow's side effects
  and `FinishRun` re-runs that workflow after `ClaimTTL`. The UI and the
  documentation should say so. Making actions idempotent (for example a unit
  alarm keyed by `inbox_id+node`) is follow-up work.
- **No loss** for entity changes: the row commits atomically with the change.
- **Latency**: about the Redis round trip, normally milliseconds. In the worst
  case, when Redis is down or a message is lost, it is `StaleInterval + StaleAge`.

## Rollout: hard switch

There is no coordination between the old engine and the new worker, and the
gap is accepted:

- Changes made by old API instances during the rolling update write no inbox
  rows, so they start no workflows. Old instances may still hold
  `LeaseWorkflowEngine` and run the audit-cursor engine, so changes may also
  run twice for a short time.
- The `00047` migration drops `workflow_cursor`. An old instance still running
  the engine then fails its cursor reads and only logs errors until it is
  replaced, because the engine retries every `workflowRetry`. This is
  harmless, but expect error logs during the deploy.
- Start the worker together with the new API version. Inbox rows written
  before any worker runs are drained on the worker's startup.
- Note the deploy time in the release notes, so operators can check the
  workflows around it.

## Implementation steps (one PR each)

1. **Domain**: inbox types, payloads, `*Events(before, after)` derivation, and
   the cascade depth in context. Port the trigger tests.
2. **Schema and store**: migration, `integrity.go`, the Postgres `InboxStore`,
   and `enqueue` in `writeTx` with a publisher hook (no-op for now). Repo tests
   with `pgtest`, covering claim races, order blocking, stale reclaim and dedup.
3. **Emit**: wire `enqueue` into the missions, tasks, mission-units and
   patients repositories. Inventory test. The old engine still runs; the rows
   pile up harmlessly, or a temporary cleanup is added.
4. **Transport**: `rediscluster.InboxStream`, tested with testcontainers Redis.
   Wire the publisher into `writeTx`.
5. **Worker**: `usecase.InboxWorker` and the workflow handler, with tests using
   fakes for crash and re-run, failed runs, cascade, ordering and startup drain.
   Then `cmd/worker` with config, the shared wiring package and the CLAUDE.md
   update.
6. **FMS and due**: `UnitStatusInbox` in the API, and the `DueScanner` in the
   worker under `LeaseWorkflowDue`, with the `UnitStatusPayload` and
   `task_due` handlers. Add the failed-row retention purge to the interval
   scan.
7. **Cut over**: remove the audit-cursor engine, `workflow_cursor` and the
   cause state. Update Docker, compose and deploy. Release as a hard switch
   (see Rollout).
8. **Admin API and metrics**: `WorkerInboxService`, the four endpoints,
   `openapi.yaml.tmpl`, handler tests and the inbox gauges and counters.

Each step ends with `make lint test`.

## Open questions

None. All are settled; see Decisions.
