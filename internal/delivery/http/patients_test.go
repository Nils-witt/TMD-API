package http_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nils-witt/universal-go-api/internal/testutil"
)

func TestPatientEndpoints(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)
	open := func(event string) string {
		t.Helper()

		id := testutil.As[string](t, e.json(false, http.MethodPost, "/api/v1/missions", `{"occurred_event":"`+event+`"}`, 201)["id"])
		e.json(false, http.MethodPatch, "/api/v1/missions/"+id, `{"status":"open"}`, 200)

		return id
	}
	a, b := open("Fire"), open("Flood")

	// svc-backup holds no patient permission.
	wantDetail(t, e.json(false, http.MethodGet, "/api/v1/patients", "", 403), "patients.view")
	wantDetail(t, e.json(false, http.MethodPost, "/api/v1/patients", `{"missions":["`+a+`"]}`, 403), "patients.edit")

	e.json(true, http.MethodPost, "/api/v1/patients", `{}`, 422)
	e.json(true, http.MethodPost, "/api/v1/patients", `{"missions":[]}`, 422)
	e.json(true, http.MethodPost, "/api/v1/patients", `{"missions":["`+missingID+`"]}`, 422)
	e.json(true, http.MethodPost, "/api/v1/patients", `{"missions":["`+a+`"],"birth_date":"17.05.1980"}`, 400)

	tomorrow := time.Now().AddDate(0, 0, 2).Format(time.DateOnly)
	e.json(true, http.MethodPost, "/api/v1/patients", `{"missions":["`+a+`"],"birth_date":"`+tomorrow+`"}`, 400)
	e.json(true, http.MethodPost, "/api/v1/patients", `{"missions":["`+a+`"],"last_name":"`+strings.Repeat("x", 201)+`"}`, 400)

	p := e.json(true, http.MethodPost, "/api/v1/patients",
		`{"first_name":"Jane","last_name":"Doe","birth_date":"1980-05-17","event":"City run","missions":["`+a+`"]}`, 201)

	id := testutil.As[string](t, p["id"])
	if p["birth_date"] != "1980-05-17" || p["closed_at"] != nil || p["created_by"] != userJDoe {
		t.Fatalf("created %v", p)
	}

	if ms, _ := p[entityMissions].([]any); len(ms) != 1 || ms[0] != a {
		t.Fatalf("missions %v", p[entityMissions])
	}

	unknown := e.json(true, http.MethodPost, "/api/v1/patients", `{"missions":["`+b+`"]}`, 201)
	if unknown["first_name"] != nil || unknown["birth_date"] != nil {
		t.Fatalf("unknown patient %v", unknown)
	}

	list := testutil.As[[]any](t, e.json(true, http.MethodGet, "/api/v1/patients?q=doe%2C+jan&event=city", "", 200)["patients"])
	if len(list) != 1 || testutil.As[map[string]any](t, list[0])["id"] != id {
		t.Fatalf("search %v", list)
	}

	if n := len(testutil.As[[]any](t, e.json(true, http.MethodGet, "/api/v1/patients?scope=global", "", 200)["patients"])); n != 2 {
		t.Errorf("global scope: %d patients", n)
	}

	e.json(true, http.MethodGet, "/api/v1/patients?closed=maybe", "", 400)

	// If-Match guards the patient's fields.
	rec := e.do(true, http.MethodPatch, "/api/v1/patients/"+id, "application/merge-patch+json",
		strings.NewReader(`{"event":null}`), "If-Match", `"2000-01-01T00:00:00.000Z"`)
	expect(t, rec, http.StatusPreconditionFailed)

	patched := e.json(true, http.MethodPatch, "/api/v1/patients/"+id, `{"event":null,"missions":["ignored"]}`, 200)
	if patched["event"] != nil || patched["first_name"] != "Jane" {
		t.Fatalf("patched %v", patched)
	}

	// Links.
	linked := e.json(true, http.MethodPost, "/api/v1/patients/"+id+"/missions", `{"mission":"`+b+`"}`, 200)
	if ms, _ := linked[entityMissions].([]any); len(ms) != 2 {
		t.Fatalf("linked %v", linked)
	}

	e.json(true, http.MethodPost, "/api/v1/patients/"+id+"/missions", `{"mission":"`+b+`"}`, 409)
	// Unlinking needs a reason.
	e.json(true, http.MethodDelete, "/api/v1/patients/"+id+"/missions/"+a, "", 400)
	e.json(true, http.MethodDelete, "/api/v1/patients/"+id+"/missions/"+a, `{"reason":" "}`, 400)
	e.json(true, http.MethodDelete, "/api/v1/patients/"+id+"/missions/"+a, `{"reason":"test"}`, 200)
	wantDetail(t, e.json(true, http.MethodDelete, "/api/v1/patients/"+id+"/missions/"+b, `{"reason":"test"}`, 409), "last mission")

	// A closed mission freezes its links, not the patient.
	e.json(false, http.MethodPatch, "/api/v1/missions/"+b, `{"status":"closed"}`, 200)
	e.json(true, http.MethodPost, "/api/v1/patients/"+id+"/missions", `{"mission":"`+a+`"}`, 200)
	e.json(true, http.MethodDelete, "/api/v1/patients/"+id+"/missions/"+b, `{"reason":"test"}`, 409)
	e.json(true, http.MethodPatch, "/api/v1/patients/"+id, `{"event":"Later"}`, 200)

	if got := e.json(true, http.MethodGet, "/api/v1/patients/"+testutil.As[string](t, unknown["id"]), "", 200); got["closed_at"] == nil {
		t.Errorf("patient of a closed mission: closed_at %v", got["closed_at"])
	}

	if n := len(testutil.As[[]any](t, e.json(true, http.MethodGet, "/api/v1/patients", "", 200)["patients"])); n != 1 {
		t.Errorf("open patients: %d", n)
	}

	if n := len(testutil.As[[]any](t, e.json(true, http.MethodGet, "/api/v1/patients?closed=true", "", 200)["patients"])); n != 2 {
		t.Errorf("with closed: %d", n)
	}

	e.json(true, http.MethodDelete, "/api/v1/patients/"+id, `{"reason":"test"}`, 204)
	e.json(true, http.MethodGet, "/api/v1/patients/"+id, "", 404)

	if len(e.auditOf("patients", id)) < 3 {
		t.Error("the patient's changes are not in the audit log")
	}
}

func TestWorkflowInbox_Patients(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)
	ctx := t.Context()
	scan := func() {
		t.Helper()

		if err := e.worker.Drain(ctx); err != nil {
			t.Fatal(err)
		}
	}
	open := func(event string) string {
		t.Helper()

		id := testutil.As[string](t, e.json(false, http.MethodPost, "/api/v1/missions", `{"occurred_event":"`+event+`"}`, 201)["id"])
		e.json(false, http.MethodPatch, "/api/v1/missions/"+id, `{"status":"open"}`, 200)

		return id
	}
	a, b := open("Fire"), open("Hospital")

	scan()

	// Created: log the count and link the patient to the hospital mission.
	created := `{"name":"Created","graph":{"nodes":[
 {"id":"trigger","kind":"patient_created","position":{"x":0,"y":0}},
 {"id":"load","kind":"load_patients","position":{"x":0,"y":100}},
 {"id":"log","kind":"add_log_entry","params":{"text":"{{steps.load.count}} patients, new: {{trigger.patient.last_name}}"},"position":{"x":0,"y":200}},
 {"id":"link","kind":"link_patient","params":{"mission":{"value":"` + b + `"}},"position":{"x":0,"y":300}}
],"edges":[{"from":"trigger","port":"next","to":"load"},{"from":"load","port":"next","to":"log"},{"from":"log","port":"next","to":"link"}]}}`
	linked := `{"name":"Linked","graph":{"nodes":[
 {"id":"trigger","kind":"patient_linked","position":{"x":0,"y":0}},
 {"id":"log","kind":"add_log_entry","params":{"text":"Linked {{trigger.patient.last_name}}"},"position":{"x":0,"y":100}}
],"edges":[{"from":"trigger","port":"next","to":"log"}]}}`

	unlinked := `{"name":"Unlinked","graph":{"nodes":[
 {"id":"trigger","kind":"patient_unlinked","position":{"x":0,"y":0}},
 {"id":"log","kind":"add_log_entry","params":{"text":"Unlinked {{trigger.patient.last_name}}"},"position":{"x":0,"y":100}}
],"edges":[{"from":"trigger","port":"next","to":"log"}]}}`
	for _, w := range []string{created, linked, unlinked} {
		e.json(true, http.MethodPost, "/api/v1/workflows", w, 201)
	}

	p := e.json(true, http.MethodPost, "/api/v1/patients", `{"last_name":"Doe","missions":["`+a+`"]}`, 201)

	scan()
	scan()

	texts := func(mission string) []string {
		t.Helper()

		var out []string
		for _, en := range testutil.As[[]any](t, e.json(false, http.MethodGet, "/api/v1/log-entries?mission="+mission, "", 200)["log_entries"]) {
			out = append(out, testutil.As[string](t, testutil.As[map[string]any](t, en)["text"]))
		}

		return out
	}
	if got := texts(a); len(got) != 1 || got[0] != "1 patients, new: Doe" {
		t.Fatalf("log of the first mission %v", got)
	}
	// The workflow's link starts Linked, not Created again.
	if got := texts(b); len(got) != 1 || got[0] != "Linked Doe" {
		t.Fatalf("log of the hospital mission %v", got)
	}

	got := e.json(true, http.MethodGet, "/api/v1/patients/"+testutil.As[string](t, p["id"]), "", 200)
	if ms, _ := got[entityMissions].([]any); len(ms) != 2 {
		t.Fatalf("patient %v", got)
	}

	e.json(true, http.MethodDelete, "/api/v1/patients/"+testutil.As[string](t, p["id"])+"/missions/"+a, `{"reason":"test"}`, 200)
	scan()

	if got := texts(a); len(got) != 2 || got[0] != "Unlinked Doe" {
		t.Fatalf("log after unlinking %v", got)
	}
	// Deleting the patient is no unlink.
	e.json(true, http.MethodDelete, "/api/v1/patients/"+testutil.As[string](t, p["id"]), `{"reason":"test"}`, 204)
	scan()

	if got := texts(b); len(got) != 1 {
		t.Fatalf("log after deleting %v", got)
	}
}
