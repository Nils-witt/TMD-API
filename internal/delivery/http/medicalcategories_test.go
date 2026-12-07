package http_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/nils-witt/universal-go-api/internal/testutil"
)

func TestMedicalCategoryEndpoints(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)

	const path = "/api/v1/medical-categories"

	// Readable by everyone, written with catalogs.manage.
	e.json(false, http.MethodGet, path, "", 200)
	e.json(false, http.MethodPost, path, `{"name":"Trauma"}`, 403)

	e.json(true, http.MethodPost, path, `{"name":"  "}`, 400)
	e.json(true, http.MethodPost, path, `{"name":"`+strings.Repeat("x", 201)+`"}`, 400)
	e.json(true, http.MethodPost, path, `{"name":"Orphan","parent_id":"`+missingID+`"}`, 422)

	trauma := e.json(true, http.MethodPost, path, `{"name":"Trauma"}`, 201)
	if trauma["parent_id"] != nil {
		t.Fatalf("top level category %v", trauma)
	}

	traumaID := testutil.As[string](t, trauma["id"])
	fracture := e.json(true, http.MethodPost, path, `{"name":"Fracture","parent_id":"`+traumaID+`"}`, 201)

	fractureID := testutil.As[string](t, fracture["id"])
	if fracture["parent_id"] != traumaID {
		t.Fatalf("child category %v", fracture)
	}

	open := testutil.As[string](t, e.json(true, http.MethodPost, path, `{"name":"Open","parent_id":"`+fractureID+`"}`, 201)["id"])

	// Names are unique among siblings only.
	e.json(true, http.MethodPost, path, `{"name":"fracture","parent_id":"`+traumaID+`"}`, 409)
	e.json(true, http.MethodPost, path, `{"name":"Fracture"}`, 201)

	// No cycles: neither itself nor one below it is a parent.
	e.json(true, http.MethodPatch, path+"/"+traumaID, `{"parent_id":"`+traumaID+`"}`, 400)
	e.json(true, http.MethodPatch, path+"/"+traumaID, `{"parent_id":"`+open+`"}`, 400)

	moved := e.json(true, http.MethodPatch, path+"/"+open, `{"parent_id":null}`, 200)
	if moved["parent_id"] != nil {
		t.Fatalf("moved to the top level %v", moved)
	}

	e.json(true, http.MethodPatch, path+"/"+open, `{"parent_id":"`+fractureID+`"}`, 200)

	// A category with subcategories cannot be deleted.
	e.json(true, http.MethodDelete, path+"/"+fractureID, "", 409)

	// Patients refer to an active category; a deleted one stays on them.
	mission := testutil.As[string](t, e.json(false, http.MethodPost, "/api/v1/missions", `{"occurred_event":"Fire"}`, 201)["id"])
	e.json(false, http.MethodPatch, "/api/v1/missions/"+mission, `{"status":"open"}`, 200)

	p := e.json(true, http.MethodPost, "/api/v1/patients", `{"missions":["`+mission+`"],"medical_category":"`+open+`"}`, 201)
	if p["medical_category"] != open || p["critical_category"] != "not_set" {
		t.Fatalf("patient %v", p)
	}

	pid := testutil.As[string](t, p["id"])

	e.json(true, http.MethodPost, "/api/v1/patients", `{"missions":["`+mission+`"],"medical_category":"`+missingID+`"}`, 422)
	e.json(true, http.MethodPost, "/api/v1/patients", `{"missions":["`+mission+`"],"critical_category":"blue"}`, 400)

	e.json(true, http.MethodDelete, path+"/"+open, "", 204)
	e.json(true, http.MethodGet, path+"/"+open, "", 404)

	kept := e.json(true, http.MethodPatch, "/api/v1/patients/"+pid, `{"critical_category":"red"}`, 200)
	if kept["medical_category"] != open || kept["critical_category"] != "red" {
		t.Fatalf("patient after deleting its category %v", kept)
	}

	e.json(true, http.MethodPatch, "/api/v1/patients/"+pid, `{"medical_category":"`+open+`"}`, 200)
	e.json(true, http.MethodPatch, "/api/v1/patients/"+pid, `{"medical_category":"`+fractureID+`"}`, 200)
	e.json(true, http.MethodPatch, "/api/v1/patients/"+pid, `{"medical_category":"`+open+`"}`, 422)

	cleared := e.json(true, http.MethodPatch, "/api/v1/patients/"+pid, `{"medical_category":null,"critical_category":null}`, 200)
	if cleared["medical_category"] != nil || cleared["critical_category"] != "not_set" {
		t.Fatalf("cleared %v", cleared)
	}
}
