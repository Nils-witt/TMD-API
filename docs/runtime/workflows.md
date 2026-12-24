# Workflows

A workflow is a no-code rule the API applies on its own: when its trigger happens, it runs its filters and actions. Workflows are built in the SPA's workflow editor, or through `/api/v1/workflows`, and run on the workflow workers (`api-worker`), not on the API instances.

| Routes | Needs |
|---|---|
| `GET /api/v1/workflows`, `GET …/{id}`, `GET /api/v1/workflows/catalog` | `workflows.view` |
| `POST /api/v1/workflows`, `PUT`/`PATCH …/{id}` | `workflows.edit` |
| `DELETE …/{id}` | `workflows.manage` |
| `GET /api/v1/worker-inbox`, `GET …/{id}` | `workflows.view` |
| `DELETE /api/v1/worker-inbox/{id}` (dismiss), `POST …/{id}/retry` | `workflows.manage` |

## The graph

A workflow has a name (unique among the active workflows, ignoring case), an `enabled` flag and a graph: nodes and the edges between them. Exactly one node is the trigger; edges leave a node at one of its ports and enter another, a port has at most one edge, and the edges form no cycle. Nodes the trigger does not lead to are kept as drafts but never run. A graph that is not valid is refused when it is saved.

`GET /api/v1/workflows/catalog` lists every node kind with its label, description, parameters and ports; the editor is built from it. The kinds:

- **Triggers**: `mission_created`, `mission_status_changed`, `task_created`, `task_done`, `task_undone`, `task_due` (the scheduled time of a task comes while it is neither done nor archived), `unit_assigned`, `last_unit_released`, `unit_status_changed`, `patient_created`, `patient_linked`, `patient_unlinked`.
- **Filters**: `compare`, `mission_status`, `mission_has_tag`.
- **Actions**: `set_mission_status`, `update_mission`, `add_mission_tag`, `remove_mission_tag`, `load_mission`, `add_log_entry`, `create_task`, `set_variable`, `load_patients`, `link_patient`, `release_unit`, `send_unit_alarm`, `send_unit_notification` (an update or the abort of a mission).

An action may store its output in a variable that later nodes refer to.

## Tasks with actions

A workflow can create a task with an action: a **webhook** that is sent when a user executes the task (`POST /api/v1/tasks/{id}/execute`). Where webhooks may go is set at startup: `TASK_WEBHOOK_TIMEOUT`, `TASK_WEBHOOK_ALLOW_PRIVATE` and `TASK_WEBHOOK_ALLOWED_HOSTS` (see [Environment variables](../configuration/environment.md)).

## The worker inbox

Every change that may start workflows writes a row to the worker inbox, which the workers claim and run (see [High availability](../operations/high-availability.md)). The inbox lists the events waiting, being run and failed, each with its runs. A failed row stays for `WORKER_FAILED_RETENTION`; it can be retried or dismissed. The worker metrics `tmd_api_worker_inbox_*` show its state ([Observability](../operations/observability.md)).
