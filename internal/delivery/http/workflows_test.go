package http_test

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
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
	wantDetail(t, e.json(false, http.MethodGet, "/api/v1/workflows", "", 403), "missing required group")
	wantDetail(t, e.json(false, http.MethodGet, "/api/v1/workflows/catalog", "", 403), "missing required group")

	catalog := e.json(true, http.MethodGet, "/api/v1/workflows/catalog", "", 200)
	if nodes, _ := catalog["nodes"].([]any); len(nodes) != 21 || len(catalog["compare_ops"].([]any)) == 0 {
		t.Fatalf("catalog %v", catalog)
	}

	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/workflows", `{"name":"x"}`, 400), "graph is required")
	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/workflows", `{"name":"x","graph":{"nodes":[],"edges":[]}}`, 400), "trigger")
	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/workflows", `{"name":" ","graph":`+doneGraph+`}`, 400), "name")

	w := e.json(true, http.MethodPost, "/api/v1/workflows", `{"name":"On done","graph":`+doneGraph+`}`, 201)
	id, _ := w["id"].(string)
	graph, _ := w["graph"].(map[string]any)
	if w["enabled"] != true || w["created_by"] != "jdoe" || len(graph["nodes"].([]any)) != 3 {
		t.Fatalf("created %v", w)
	}
	// The parameters are returned in their canonical form, defaults included.
	if params := fmt.Sprint(graph["nodes"].([]any)[1].(map[string]any)["params"]); !strings.Contains(params, "trigger.mission") {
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

func TestWorkflowEngine(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)
	ctx := t.Context()

	// The first scan starts at the newest change: what came before triggers
	// nothing.
	before := e.json(false, http.MethodPost, "/api/v1/missions", `{"occurred_event":"Before"}`, 201)["id"].(string)
	e.json(true, http.MethodPost, "/api/v1/workflows", `{"name":"On done","graph":`+doneGraph+`}`, 201)
	scan := func() {
		t.Helper()
		time.Sleep(5 * time.Millisecond) // settle 0 reads up to the current millisecond
		if err := e.engine.Scan(ctx); err != nil {
			t.Fatal(err)
		}
	}
	scan()
	e.json(false, http.MethodPatch, "/api/v1/missions/"+before, `{"status":"open"}`, 200)

	mission := e.json(false, http.MethodPost, "/api/v1/missions", `{"occurred_event":"Fire"}`, 201)["id"].(string)
	e.json(false, http.MethodPatch, "/api/v1/missions/"+mission, `{"status":"open"}`, 200)
	e.json(false, http.MethodPatch, "/api/v1/missions/"+mission, `{"status":"done"}`, 200)
	scan()

	entries := e.json(false, http.MethodGet, "/api/v1/log-entries?mission="+mission, "", 200)["log_entries"].([]any)
	if len(entries) != 1 {
		t.Fatalf("log entries %v", entries)
	}
	entry := entries[0].(map[string]any)
	if entry["text"] != "Done: Fire" || entry["sender"] != "Workflow On done" || entry["created_by"] != "workflow:On done" {
		t.Errorf("entry %v", entry)
	}
	tasks := e.json(false, http.MethodGet, "/api/v1/tasks?mission="+mission, "", 200)["tasks"].([]any)
	if len(tasks) != 1 || tasks[0].(map[string]any)["name"] != "Report Fire" || tasks[0].(map[string]any)["scheduled_at"] == nil {
		t.Fatalf("tasks %v", tasks)
	}

	// A second scan repeats nothing.
	scan()
	if n := len(e.json(false, http.MethodGet, "/api/v1/log-entries?mission="+mission, "", 200)["log_entries"].([]any)); n != 1 {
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
	looping := e.json(false, http.MethodPost, "/api/v1/missions", `{"occurred_event":"Loop"}`, 201)["id"].(string)
	e.json(false, http.MethodPatch, "/api/v1/missions/"+looping, `{"status":"open"}`, 200)
	for range 2 * 8 {
		scan()
	}
	changes, err := e.audit.List(ctx, domain.AuditFilter{EntityType: "missions", EntityID: looping, Limit: 100})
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

func TestWorkflowEngine_TaskDue(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)
	ctx := t.Context()

	e.json(true, http.MethodPost, "/api/v1/workflows", `{"name":"Due","graph":{"nodes":[
 {"id":"trigger","kind":"task_due","position":{"x":0,"y":0}},
 {"id":"log","kind":"add_log_entry","params":{"text":"Due: {{trigger.task.name}}"},"position":{"x":0,"y":100}}
],"edges":[{"from":"trigger","port":"next","to":"log"}]}}`, 201)
	mission := e.json(false, http.MethodPost, "/api/v1/missions", `{"occurred_event":"Fire"}`, 201)["id"].(string)
	at := time.Now().Add(time.Hour).UTC()
	e.json(false, http.MethodPost, "/api/v1/tasks",
		`{"mission":"`+mission+`","name":"Call back","scheduled_at":"`+at.Format(time.RFC3339)+`"}`, 201)

	next, err := e.engine.HandleDue(ctx)
	if err != nil || next == nil || !next.Equal(at.Truncate(time.Second)) {
		t.Fatalf("HandleDue() = %v, %v; want next %v", next, err, at)
	}
	count := func() int {
		return len(e.json(false, http.MethodGet, "/api/v1/log-entries?mission="+mission, "", 200)["log_entries"].([]any))
	}
	if n := count(); n != 0 {
		t.Fatalf("%d log entries before the time", n)
	}

	// The time comes.
	e.engine.SetClock(func() time.Time { return at.Add(time.Minute) }, 0)
	if next, err := e.engine.HandleDue(ctx); err != nil || next != nil {
		t.Fatalf("HandleDue() = %v, %v; want no next", next, err)
	}
	if n := count(); n != 1 {
		t.Errorf("%d log entries once due, want 1", n)
	}
	// It is due once.
	if _, err := e.engine.HandleDue(ctx); err != nil || count() != 1 {
		t.Errorf("due again: %v, %d entries", err, count())
	}
}

func TestWorkflowEngine_Units(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)
	ctx := t.Context()
	scan := func() {
		t.Helper()
		time.Sleep(5 * time.Millisecond) // settle 0 reads up to the current millisecond
		if err := e.engine.Scan(ctx); err != nil {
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
		for _, entry := range e.json(false, http.MethodGet, "/api/v1/log-entries?mission="+mission, "", 200)["log_entries"].([]any) {
			out = append(out, entry.(map[string]any)["text"].(string))
		}
		slices.Sort(out)
		return out
	}

	mission := e.json(false, http.MethodPost, "/api/v1/missions", `{"occurred_event":"Fire"}`, 201)["id"].(string)
	e.json(false, http.MethodPost, "/api/v1/mission-units", `{"mission":"`+mission+`","unit_id":"u1"}`, 201)
	u2 := e.json(false, http.MethodPost, "/api/v1/mission-units", `{"mission":"`+mission+`","unit_id":"u2"}`, 201)["id"].(string)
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
	if err := e.engine.HandleUnitStatus(ctx, domain.UnitStatusChange{UnitID: "u2", From: &from, To: &onScene, At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	// u1 going on scene is released by the workflow, the last unit.
	if err := e.engine.HandleUnitStatus(ctx, domain.UnitStatusChange{UnitID: "u1", From: &from, To: &onScene, At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if v := e.json(false, http.MethodGet, "/api/v1/mission-units?active=true", "", 200); len(v["mission_units"].([]any)) != 0 {
		t.Fatalf("not released: %v", v)
	}
	scan()
	if got := texts(mission); len(got) != 3 || got[0] != "All released, last RTW 1" {
		t.Fatalf("after the last release: %q", got)
	}

	// Closing a mission releases its units at once: one run. A closed
	// mission takes no log entries, so this one notes it elsewhere.
	notes := e.json(false, http.MethodPost, "/api/v1/missions", `{"occurred_event":"Notes"}`, 201)["id"].(string)
	e.json(true, http.MethodPost, "/api/v1/workflows", `{"name":"Note release","graph":{"nodes":[
 {"id":"trigger","kind":"last_unit_released","position":{"x":0,"y":0}},
 {"id":"log","kind":"add_log_entry","params":{"mission":{"value":"`+notes+`"},"text":"Released {{trigger.mission.occurred_event}}"},"position":{"x":0,"y":100}}
],"edges":[{"from":"trigger","port":"next","to":"log"}]}}`, 201)
	closing := e.json(false, http.MethodPost, "/api/v1/missions", `{"occurred_event":"Flood"}`, 201)["id"].(string)
	e.json(false, http.MethodPost, "/api/v1/mission-units", `{"mission":"`+closing+`","unit_id":"u1"}`, 201)
	e.json(false, http.MethodPost, "/api/v1/mission-units", `{"mission":"`+closing+`","unit_id":"u2"}`, 201)
	scan()
	e.json(false, http.MethodPatch, "/api/v1/missions/"+closing, `{"status":"closed"}`, 200)
	scan()
	if got, want := texts(notes), []string{"Released Flood"}; !slices.Equal(got, want) {
		t.Errorf("closing: %q, want %q", got, want)
	}
}
