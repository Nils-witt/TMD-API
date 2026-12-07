package http_test

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/testutil"
)

// doneGraph runs on a mission set to done: it logs a line and creates a
// follow-up task due in 10 minutes.
const doneGraph = `{"nodes":[
 {"id":"trigger","kind":"mission_status_changed","params":{"to_statuses":["done"]},"position":{"x":0,"y":0}},
 {"id":"log","kind":"add_log_entry","params":{"text":"Done: {{trigger.mission.occurred_event}}"},"position":{"x":0,"y":100}},
 {"id":"task","kind":"create_task","params":{"name":"Report {{trigger.mission.occurred_event}}","offset_minutes":10},"position":{"x":0,"y":200}}
],"edges":[{"from":"trigger","port":"next","to":"log"},{"from":"log","port":"next","to":"task"}]}`

func TestWorkflowEndpoints(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)

	// Admins only, reads included.
	wantDetail(t, e.json(false, http.MethodGet, "/api/v1/workflows", "", 403), "needs permission")
	wantDetail(t, e.json(false, http.MethodGet, "/api/v1/workflows/catalog", "", 403), "needs permission")

	catalog := e.json(true, http.MethodGet, "/api/v1/workflows/catalog", "", 200)
	if nodes, _ := catalog["nodes"].([]any); len(nodes) != 27 || len(testutil.As[[]any](t, catalog["compare_ops"])) == 0 {
		t.Fatalf("catalog %v", catalog)
	}

	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/workflows", `{"name":"x"}`, 400), "graph is required")
	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/workflows", `{"name":"x","graph":{"nodes":[],"edges":[]}}`, 400), "trigger")
	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/workflows", `{"name":" ","graph":`+doneGraph+`}`, 400), fieldName)

	w := e.json(true, http.MethodPost, "/api/v1/workflows", `{"name":"On done","graph":`+doneGraph+`}`, 201)
	id, _ := w["id"].(string)

	graph, _ := w["graph"].(map[string]any)
	if w["enabled"] != true || w["created_by"] != userJDoe || len(testutil.As[[]any](t, graph["nodes"])) != 3 {
		t.Fatalf("created %v", w)
	}
	// The parameters are returned in their canonical form, defaults included.
	if params := fmt.Sprint(testutil.As[map[string]any](t, testutil.As[[]any](t, graph["nodes"])[1])["params"]); !strings.Contains(params, "trigger.mission") {
		t.Errorf("log params %s, want the default mission", params)
	}

	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/workflows", `{"name":"on DONE","graph":`+doneGraph+`}`, 409), "already exists")

	if got := e.json(true, http.MethodPatch, "/api/v1/workflows/"+id, `{"enabled":false}`, 200); got["enabled"] != false {
		t.Errorf("patched %v", got)
	}

	list := e.json(true, http.MethodGet, "/api/v1/workflows", "", 200)
	if ws, _ := list["workflows"].([]any); len(ws) != 1 {
		t.Errorf("list %v", list)
	}

	e.json(true, http.MethodDelete, "/api/v1/workflows/"+id, "", 204)
	e.json(true, http.MethodGet, "/api/v1/workflows/"+id, "", 404)
}

func TestWorkflowInbox(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)
	ctx := t.Context()

	// A change of a mission handled before: opening it matches no workflow.
	before := testutil.As[string](t, e.json(false, http.MethodPost, "/api/v1/missions", `{"occurred_event":"Before"}`, 201)["id"])
	e.json(true, http.MethodPost, "/api/v1/workflows", `{"name":"On done","graph":`+doneGraph+`}`, 201)

	scan := func() {
		t.Helper()

		if err := e.worker.Drain(ctx); err != nil {
			t.Fatal(err)
		}
	}
	scan()
	e.json(false, http.MethodPatch, "/api/v1/missions/"+before, `{"status":"open"}`, 200)

	mission := testutil.As[string](t, e.json(false, http.MethodPost, "/api/v1/missions", `{"occurred_event":"Fire"}`, 201)["id"])
	e.json(false, http.MethodPatch, "/api/v1/missions/"+mission, `{"status":"open"}`, 200)
	e.json(false, http.MethodPatch, "/api/v1/missions/"+mission, `{"status":"done"}`, 200)
	scan()

	entries := testutil.As[[]any](t, e.json(false, http.MethodGet, "/api/v1/log-entries?mission="+mission, "", 200)["log_entries"])
	if len(entries) != 1 {
		t.Fatalf("log entries %v", entries)
	}

	entry := testutil.As[map[string]any](t, entries[0])
	if entry["text"] != "Done: Fire" || entry["sender"] != "Workflow On done" || entry["created_by"] != "workflow:On done" {
		t.Errorf("entry %v", entry)
	}

	tasks := testutil.As[[]any](t, e.json(false, http.MethodGet, "/api/v1/tasks?mission="+mission, "", 200)["tasks"])
	if len(tasks) != 1 || testutil.As[map[string]any](t, tasks[0])[fieldName] != "Report Fire" || testutil.As[map[string]any](t, tasks[0])["scheduled_at"] == nil {
		t.Fatalf("tasks %v", tasks)
	}

	// A second scan repeats nothing.
	scan()

	if n := len(testutil.As[[]any](t, e.json(false, http.MethodGet, "/api/v1/log-entries?mission="+mission, "", 200)["log_entries"])); n != 1 {
		t.Errorf("after a rescan: %d log entries", n)
	}

	// Two workflows setting each other's trigger status loop until the
	// cascade stops them.
	loop := func(name, from, to string) string {
		return `{"name":"` + name + `","graph":{"nodes":[
 {"id":"trigger","kind":"mission_status_changed","params":{"to_statuses":["` + from + `"]},"position":{"x":0,"y":0}},
 {"id":"set","kind":"set_mission_status","params":{"status":"` + to + `"},"position":{"x":0,"y":100}}
],"edges":[{"from":"trigger","port":"next","to":"set"}]}}`
	}
	e.json(true, http.MethodPost, "/api/v1/workflows", loop("Open to progress", "open", "in-progress"), 201)
	e.json(true, http.MethodPost, "/api/v1/workflows", loop("Progress to open", "in-progress", "open"), 201)
	looping := testutil.As[string](t, e.json(false, http.MethodPost, "/api/v1/missions", `{"occurred_event":"Loop"}`, 201)["id"])
	e.json(false, http.MethodPatch, "/api/v1/missions/"+looping, `{"status":"open"}`, 200)

	for range 2 * 8 {
		scan()
	}

	changes, err := e.audit.List(ctx, domain.AuditFilter{EntityType: entityMissions, EntityID: looping, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}

	byWorkflow := 0

	for _, c := range changes {
		if strings.HasPrefix(c.Actor, "workflow:") {
			byWorkflow++
		}
	}

	if byWorkflow != 8 {
		t.Errorf("%d changes by workflows, want the cascade stopped after 8", byWorkflow)
	}
}

func TestWorkflowInbox_TaskDue(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)
	ctx := t.Context()
	drain := func() {
		t.Helper()

		if err := e.worker.Drain(ctx); err != nil {
			t.Fatal(err)
		}
	}

	e.json(true, http.MethodPost, "/api/v1/workflows", `{"name":"Due","graph":{"nodes":[
 {"id":"trigger","kind":"task_due","position":{"x":0,"y":0}},
 {"id":"log","kind":"add_log_entry","params":{"text":"Due: {{trigger.task.name}}"},"position":{"x":0,"y":100}}
],"edges":[{"from":"trigger","port":"next","to":"log"}]}}`, 201)
	mission := testutil.As[string](t, e.json(false, http.MethodPost, "/api/v1/missions", `{"occurred_event":"Fire"}`, 201)["id"])
	at := time.Now().Add(time.Hour).UTC()
	e.json(false, http.MethodPost, "/api/v1/tasks",
		`{"mission":"`+mission+`","name":"Call back","scheduled_at":"`+at.Format(time.RFC3339)+`"}`, 201)
	// Done after it was recorded due, before it ran: it runs nothing.
	done := testutil.As[string](t, e.json(false, http.MethodPost, "/api/v1/tasks",
		`{"mission":"`+mission+`","name":"Done meanwhile","scheduled_at":"`+at.Format(time.RFC3339)+`"}`, 201)["id"])

	next, err := e.due.Scan(ctx)
	if err != nil || next == nil || !next.Equal(at.Truncate(time.Second)) {
		t.Fatalf("Scan() = %v, %v; want next %v", next, err, at)
	}

	drain()

	count := func() int {
		return len(testutil.As[[]any](t, e.json(false, http.MethodGet, "/api/v1/log-entries?mission="+mission, "", 200)["log_entries"]))
	}
	if n := count(); n != 0 {
		t.Fatalf("%d log entries before the time", n)
	}

	// The time comes.
	e.due.SetClock(func() time.Time { return at.Add(time.Minute) })

	if next, err := e.due.Scan(ctx); err != nil || next != nil {
		t.Fatalf("Scan() = %v, %v; want no next", next, err)
	}

	e.json(false, http.MethodPost, "/api/v1/tasks/"+done+"/done", "", 200)
	drain()

	entries := testutil.As[[]any](t, e.json(false, http.MethodGet, "/api/v1/log-entries?mission="+mission, "", 200)["log_entries"])
	if len(entries) != 1 || testutil.As[map[string]any](t, entries[0])["text"] != "Due: Call back" {
		t.Errorf("log entries once due: %v", entries)
	}
	// It is due once.
	if _, err := e.due.Scan(ctx); err != nil {
		t.Fatal(err)
	}

	drain()

	if n := count(); n != 1 {
		t.Errorf("due again: %d entries", n)
	}
}

func TestWorkflowInbox_Units(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)
	ctx := t.Context()
	scan := func() {
		t.Helper()

		if err := e.worker.Drain(ctx); err != nil {
			t.Fatal(err)
		}
	}
	scan()

	logOn := func(name, trigger, params, text string) string {
		return `{"name":"` + name + `","graph":{"nodes":[
 {"id":"trigger","kind":"` + trigger + `","params":` + params + `,"position":{"x":0,"y":0}},
 {"id":"log","kind":"add_log_entry","params":{"text":"` + text + `"},"position":{"x":0,"y":100}}
],"edges":[{"from":"trigger","port":"next","to":"log"}]}}`
	}
	e.json(true, http.MethodPost, "/api/v1/workflows", logOn("Assigned", "unit_assigned", "{}",
		"Assigned {{trigger.unit.call_sign}} ({{trigger.assignment.unit_id}})"), 201)
	e.json(true, http.MethodPost, "/api/v1/workflows", logOn("Last released", "last_unit_released", "{}",
		"All released, last {{trigger.unit.name}}"), 201)
	// On scene (4) releases the unit.
	e.json(true, http.MethodPost, "/api/v1/workflows", `{"name":"Release on 4","graph":{"nodes":[
 {"id":"trigger","kind":"unit_status_changed","params":{"to_statuses":[4],"assigned_only":true},"position":{"x":0,"y":0}},
 {"id":"release","kind":"release_unit","position":{"x":0,"y":100}}
],"edges":[{"from":"trigger","port":"next","to":"release"}]}}`, 201)
	// An unknown FMS status is invalid.
	e.json(true, http.MethodPost, "/api/v1/workflows", logOn("Bad", "unit_status_changed", `{"to_statuses":[10]}`, "x"), 400)

	texts := func(mission string) []string {
		var out []string
		for _, entry := range testutil.As[[]any](t, e.json(false, http.MethodGet, "/api/v1/log-entries?mission="+mission, "", 200)["log_entries"]) {
			out = append(out, testutil.As[string](t, testutil.As[map[string]any](t, entry)["text"]))
		}

		slices.Sort(out)

		return out
	}

	mission := testutil.As[string](t, e.json(false, http.MethodPost, "/api/v1/missions", `{"occurred_event":"Fire"}`, 201)["id"])
	e.json(false, http.MethodPost, "/api/v1/mission-units", `{"mission":"`+mission+`","unit_id":"u1"}`, 201)
	u2 := testutil.As[string](t, e.json(false, http.MethodPost, "/api/v1/mission-units", `{"mission":"`+mission+`","unit_id":"u2"}`, 201)["id"])

	scan()

	if got, want := texts(mission), []string{"Assigned RK 1 (u1)", "Assigned RK 2 (u2)"}; !slices.Equal(got, want) {
		t.Fatalf("after assigning: %q, want %q", got, want)
	}

	// Releasing one of two is not the last.
	e.json(false, http.MethodPost, "/api/v1/mission-units/"+u2+"/release", "", 200)
	scan()

	if n := len(texts(mission)); n != 2 {
		t.Fatalf("%d entries after releasing one of two", n)
	}

	// A status change of a unit on no mission does not match assigned_only.
	from, onScene := 3, 4

	u2Change := domain.UnitStatusChange{UnitID: "u2", From: &from, To: &onScene, At: time.Now()}
	if err := e.unitStatus.Record(ctx, u2Change); err != nil {
		t.Fatal(err)
	}
	// Another instance recording the same change writes no second row.
	if err := e.unitStatus.Record(ctx, u2Change); err != nil {
		t.Fatal(err)
	}
	// u1 going on scene is released by the workflow, the last unit.
	if err := e.unitStatus.Record(ctx, domain.UnitStatusChange{UnitID: "u1", From: &from, To: &onScene, At: time.Now()}); err != nil {
		t.Fatal(err)
	}

	scan()

	if v := e.json(false, http.MethodGet, "/api/v1/mission-units?active=true", "", 200); len(testutil.As[[]any](t, v["mission_units"])) != 0 {
		t.Fatalf("not released: %v", v)
	}

	if got := texts(mission); len(got) != 3 || got[0] != "All released, last RTW 1" {
		t.Fatalf("after the last release: %q", got)
	}

	// Closing a mission releases its units at once: one run. A closed
	// mission takes no log entries, so this one notes it elsewhere.
	notes := testutil.As[string](t, e.json(false, http.MethodPost, "/api/v1/missions", `{"occurred_event":"Notes"}`, 201)["id"])
	e.json(true, http.MethodPost, "/api/v1/workflows", `{"name":"Note release","graph":{"nodes":[
 {"id":"trigger","kind":"last_unit_released","position":{"x":0,"y":0}},
 {"id":"log","kind":"add_log_entry","params":{"mission":{"value":"`+notes+`"},"text":"Released {{trigger.mission.occurred_event}}"},"position":{"x":0,"y":100}}
],"edges":[{"from":"trigger","port":"next","to":"log"}]}}`, 201)
	closing := testutil.As[string](t, e.json(false, http.MethodPost, "/api/v1/missions", `{"occurred_event":"Flood"}`, 201)["id"])
	e.json(false, http.MethodPost, "/api/v1/mission-units", `{"mission":"`+closing+`","unit_id":"u1"}`, 201)
	e.json(false, http.MethodPost, "/api/v1/mission-units", `{"mission":"`+closing+`","unit_id":"u2"}`, 201)
	scan()
	e.json(false, http.MethodPatch, "/api/v1/missions/"+closing, `{"status":"closed"}`, 200)
	scan()

	if got, want := texts(notes), []string{"Released Flood"}; !slices.Equal(got, want) {
		t.Errorf("closing: %q, want %q", got, want)
	}
}

func TestWorkerInboxRoutes(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)
	ctx := t.Context()
	drain := func() {
		t.Helper()

		if err := e.worker.Drain(ctx); err != nil {
			t.Fatal(err)
		}
	}
	graph := func(logType string) string {
		return `{"nodes":[
 {"id":"trigger","kind":"mission_created","position":{"x":0,"y":0}},
 {"id":"log","kind":"add_log_entry","params":{"type":"` + logType + `","text":"Hello"},"position":{"x":0,"y":100}}
],"edges":[{"from":"trigger","port":"next","to":"log"}]}`
	}
	// The log entry type does not exist: the run fails.
	wf := e.json(true, http.MethodPost, "/api/v1/workflows", `{"name":"Fails","graph":`+graph(missingID)+`}`, 201)
	first := testutil.As[string](t, e.json(false, http.MethodPost, "/api/v1/missions", `{"occurred_event":"First"}`, 201)["id"])
	e.json(false, http.MethodPost, "/api/v1/missions", `{"occurred_event":"Second"}`, 201)
	drain()

	wantDetail(t, e.json(false, http.MethodGet, "/api/v1/worker-inbox", "", 403), "needs permission")
	wantDetail(t, e.json(true, http.MethodGet, "/api/v1/worker-inbox?status=done", "", 400), "status")

	list := testutil.As[[]any](t, e.json(true, http.MethodGet, "/api/v1/worker-inbox?status=failed&kind=workflow.mission_created", "", 200)["rows"])
	if len(list) != 2 {
		t.Fatalf("failed rows: %v", list)
	}
	// Newest first: the second mission's row.
	second, older := testutil.As[map[string]any](t, list[0]), testutil.As[map[string]any](t, list[1])
	if testutil.As[map[string]any](t, older["payload"])["mission_id"] != first {
		t.Errorf("older row %v", older)
	}

	if second["status"] != stateFailed || second["actor"] != userSvcBackup || second["error"] == nil ||
		second["claimed_until"] != nil || second["attempts"] != float64(1) {
		t.Errorf("row %v", second)
	}

	runs := testutil.As[[]any](t, second["runs"])
	if len(runs) != 1 {
		t.Fatalf("runs %v", runs)
	}

	run := testutil.As[map[string]any](t, runs[0])
	if run["workflow_id"] != wf["id"] || run["workflow_name"] != "Fails" || run["status"] != stateFailed ||
		run["error"] == nil || len(testutil.As[[]any](t, run["steps"])) != 2 {
		t.Errorf("run %v", run)
	}

	page := e.json(true, http.MethodGet, "/api/v1/worker-inbox?limit=1", "", 200)
	if len(testutil.As[[]any](t, page["rows"])) != 1 || page["next_before"] != second["id"] {
		t.Errorf("first page %v", page)
	}

	secondID, olderID := testutil.As[string](t, second["id"]), testutil.As[string](t, older["id"])
	e.json(true, http.MethodGet, "/api/v1/worker-inbox/"+secondID, "", 200)
	e.json(true, http.MethodGet, "/api/v1/worker-inbox/"+missingID, "", 404)
	e.json(false, http.MethodPost, "/api/v1/worker-inbox/"+secondID+"/retry", "", 403)

	// Fix the workflow and retry one row: it runs and is gone.
	e.json(true, http.MethodPatch, "/api/v1/workflows/"+testutil.As[string](t, wf["id"]), `{"graph":`+graph("")+`}`, 200)

	retried := e.json(true, http.MethodPost, "/api/v1/worker-inbox/"+olderID+"/retry", "", 200)
	if retried["status"] != "pending" || retried["error"] != nil || retried["failed_at"] != nil ||
		testutil.As[map[string]any](t, testutil.As[[]any](t, retried["runs"])[0])["status"] != "pending" {
		t.Errorf("retried row %v", retried)
	}
	// Pending: it belongs to the workers.
	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/worker-inbox/"+olderID+"/retry", "", 409), "not failed")
	wantDetail(t, e.json(true, http.MethodDelete, "/api/v1/worker-inbox/"+olderID, "", 409), "not failed")
	drain()
	e.json(true, http.MethodGet, "/api/v1/worker-inbox/"+olderID, "", 404)

	entries := testutil.As[[]any](t, e.json(false, http.MethodGet, "/api/v1/log-entries?mission="+first, "", 200)["log_entries"])
	if len(entries) != 1 || testutil.As[map[string]any](t, entries[0])["text"] != "Hello" {
		t.Errorf("log entries after the retry: %v", entries)
	}

	// Dismiss the other.
	e.json(false, http.MethodDelete, "/api/v1/worker-inbox/"+secondID, "", 403)
	e.json(true, http.MethodDelete, "/api/v1/worker-inbox/"+secondID, "", 204)
	e.json(true, http.MethodDelete, "/api/v1/worker-inbox/"+secondID, "", 404)

	if rows := testutil.As[[]any](t, e.json(true, http.MethodGet, "/api/v1/worker-inbox", "", 200)["rows"]); len(rows) != 0 {
		t.Errorf("rows left: %v", rows)
	}
}
