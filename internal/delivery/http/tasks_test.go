package http_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/nils-witt/universal-go-api/internal/testutil"
)

// actionGraph creates, on a mission set to open, an action task sending a
// webhook to url.
func actionGraph(url string) string {
	params, _ := json.Marshal(map[string]any{
		fieldName:                "Alert {{trigger.mission.occurred_event}}",
		"webhook_url":            url,
		"webhook_headers":        "X-Plain: visible",
		"webhook_secret_headers": "Authorization: Bearer s3cret",
		"webhook_body":           `{"task":"{{task.name}}","by":"{{execution.by}}"}`,
	})

	return `{"nodes":[
 {"id":"trigger","kind":"mission_status_changed","params":{"to_statuses":["open"]},"position":{"x":0,"y":0}},
 {"id":"task","kind":"create_task","params":` + string(params) + `,"position":{"x":0,"y":100}}
],"edges":[{"from":"trigger","port":"next","to":"task"}]}`
}

func TestActionTasks(t *testing.T) {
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

	// Users create plain tasks only.
	mission := testutil.As[string](t, e.json(false, http.MethodPost, "/api/v1/missions", `{"occurred_event":"Fire"}`, 201)["id"])
	wantDetail(t, e.json(false, http.MethodPost, "/api/v1/tasks",
		`{"mission":"`+mission+`","name":"x","action":{"kind":"webhook","url":"http://example.com"}}`, 400), "action")

	plain := e.json(false, http.MethodPost, "/api/v1/tasks", `{"mission":"`+mission+`","name":"Plain"}`, 201)
	if plain["action"] != nil || plain["action_run"] != nil {
		t.Errorf("plain task %v", plain)
	}

	e.json(false, http.MethodPost, "/api/v1/tasks/"+testutil.As[string](t, plain["id"])+"/execute", "", 409)

	// A workflow creates action tasks; one fails, the other succeeds.
	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/workflows",
		`{"name":"Bad","graph":`+actionGraph("ftp://x")+`}`, 400), "http or https")
	e.json(true, http.MethodPost, "/api/v1/workflows", `{"name":"Fails","graph":`+actionGraph(e.hooks.URL+"/hook/fail")+`}`, 201)
	e.json(true, http.MethodPost, "/api/v1/workflows", `{"name":"Works","graph":`+actionGraph(e.hooks.URL+"/hook/ok")+`}`, 201)
	scan()
	e.json(false, http.MethodPatch, "/api/v1/missions/"+mission, `{"status":"open"}`, 200)
	scan()

	byURL := map[string]map[string]any{}

	for _, v := range testutil.As[[]any](t, e.json(false, http.MethodGet, "/api/v1/tasks?mission="+mission, "", 200)["tasks"]) {
		task := testutil.As[map[string]any](t, v)
		if a, ok := task["action"].(map[string]any); ok {
			byURL[testutil.As[string](t, a["url"])] = task
		}
	}

	failing, working := byURL[e.hooks.URL+"/hook/fail"], byURL[e.hooks.URL+"/hook/ok"]
	if failing == nil || working == nil {
		t.Fatalf("action tasks %v", byURL)
	}

	action := testutil.As[map[string]any](t, working["action"])

	headers, _ := json.Marshal(action["headers"])
	if action["kind"] != "webhook" || action["method"] != "POST" || working[fieldName] != "Alert Fire" ||
		string(headers) != `[{"name":"X-Plain","secret":false,"value":"visible"},{"name":"Authorization","secret":true,"value":null}]` {
		t.Fatalf("action task %v, headers %s", working, headers)
	}

	id := testutil.As[string](t, working["id"])

	// The secret reaches neither the audit log nor the MCP tools.
	for _, c := range e.auditOf("tasks", id) {
		if raw, _ := json.Marshal(c); strings.Contains(string(raw), "s3cret") {
			t.Errorf("audit entry with the secret: %s", raw)
		}
	}

	// Action tasks are not done by hand.
	e.json(false, http.MethodPost, "/api/v1/tasks/"+id+"/done", "", 409)

	// A failed run leaves the task open.
	failed := e.json(false, http.MethodPost, "/api/v1/tasks/"+testutil.As[string](t, failing["id"])+"/execute", "", 200)

	run, _ := failed["action_run"].(map[string]any)
	if failed["done_at"] != nil || run["status"] != stateFailed || run["http_status"] != float64(500) ||
		!strings.Contains(testutil.As[string](t, run["error"]), "upstream down") {
		t.Errorf("failed run %v", failed)
	}

	// A successful run marks the task done for good.
	done := e.json(false, http.MethodPost, "/api/v1/tasks/"+id+"/execute", "", 200)

	run, _ = done["action_run"].(map[string]any)
	if done["done_by"] != userSvcBackup || done["done_at"] == nil || run["status"] != "succeeded" ||
		run["http_status"] != float64(204) || run["by"] != userSvcBackup || run["finished_at"] == nil {
		t.Errorf("executed %v", done)
	}

	var got *hookRequest

	for _, r := range e.hooks.received() {
		if r.Path == "/hook/ok" {
			got = &r
		}
	}

	if got == nil || got.Method != http.MethodPost || got.Header.Get("Authorization") != "Bearer s3cret" ||
		got.Header.Get("X-Plain") != "visible" || got.Body != `{"task":"Alert Fire","by":"svc-backup"}` {
		t.Errorf("webhook %+v", got)
	}

	e.json(false, http.MethodPost, "/api/v1/tasks/"+id+"/execute", "", 409)
	e.json(false, http.MethodDelete, "/api/v1/tasks/"+id+"/done", "", 409)
	e.json(false, http.MethodPost, "/api/v1/tasks/"+id+"/done", "", 409)
	// Its content and archiving stay editable.
	if v := e.json(false, http.MethodPatch, "/api/v1/tasks/"+id, `{"name":"Renamed","action":null}`, 200); v[fieldName] != "Renamed" || v["action"] == nil {
		t.Errorf("patched %v", v)
	}

	e.json(false, http.MethodPost, "/api/v1/tasks/"+id+"/archive", "", 200)

	// Each run is in the logbook.
	var texts []string
	for _, v := range testutil.As[[]any](t, e.json(false, http.MethodGet, "/api/v1/log-entries?mission="+mission, "", 200)["log_entries"]) {
		texts = append(texts, testutil.As[string](t, testutil.As[map[string]any](t, v)["text"]))
	}

	if all := strings.Join(texts, "\n"); !strings.Contains(all, `Task "Alert Fire" executed (webhook): HTTP 204`) ||
		!strings.Contains(all, `Task "Alert Fire" failed to execute (webhook)`) {
		t.Errorf("log entries %q", texts)
	}

	// An archived action task is not executed.
	e.json(false, http.MethodPost, "/api/v1/tasks/"+testutil.As[string](t, failing["id"])+"/archive", "", 200)
	e.json(false, http.MethodPost, "/api/v1/tasks/"+testutil.As[string](t, failing["id"])+"/execute", "", 409)
}
