package http_test

import (
	"net/http"
	"strings"
	"testing"

	"nilswitt.dev/tmd-api/internal/testutil"
)

func TestTextBlockEndpoints(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)

	const path = "/api/v1/text-blocks"

	// Readable by everyone, written with catalogs.manage.
	e.json(false, http.MethodGet, path, "", 200)
	e.json(false, http.MethodPost, path, `{"name":"Arrived","text":"Arrived on scene"}`, 403)

	e.json(true, http.MethodPost, path, `{"name":"  ","text":"x"}`, 400)
	e.json(true, http.MethodPost, path, `{"name":"Empty","text":" "}`, 400)
	e.json(true, http.MethodPost, path, `{"name":"Missing"}`, 400)
	e.json(true, http.MethodPost, path, `{"name":"`+strings.Repeat("x", 201)+`","text":"x"}`, 400)
	e.json(true, http.MethodPost, path, `{"name":"Long","text":"`+strings.Repeat("x", 10001)+`"}`, 400)
	e.json(true, http.MethodPost, path, `{"name":"Orphan","text":"x","logbook_type_id":"`+missingID+`"}`, 422)

	radio := testutil.As[string](t, e.json(true, http.MethodPost, "/api/v1/logbook-types", `{"name":"Radio"}`, 201)["id"])

	plain := e.json(true, http.MethodPost, path, `{"name":" Arrived ","text":"Arrived on scene"}`, 201)
	if plain["name"] != "Arrived" || plain["logbook_type_id"] != nil {
		t.Fatalf("text block without a type %v", plain)
	}

	b := e.json(true, http.MethodPost, path, `{"name":"Callback","text":"Called back,\nno answer","logbook_type_id":"`+radio+`"}`, 201)
	if b["logbook_type_id"] != radio || b["text"] != "Called back,\nno answer" {
		t.Fatalf("text block with a type %v", b)
	}

	id := testutil.As[string](t, b["id"])

	// Names are unique, ignoring case.
	e.json(true, http.MethodPost, path, `{"name":"arrived","text":"again"}`, 409)

	cleared := e.json(true, http.MethodPatch, path+"/"+id, `{"logbook_type_id":null}`, 200)
	if cleared["logbook_type_id"] != nil || cleared["name"] != "Callback" {
		t.Fatalf("type cleared %v", cleared)
	}

	e.json(true, http.MethodPatch, path+"/"+id, `{"logbook_type_id":"`+missingID+`"}`, 422)
	e.json(true, http.MethodPatch, path+"/"+id, `{"logbook_type_id":"`+radio+`"}`, 200)

	// A deleted logbook type stays on the block but cannot be chosen anew.
	e.json(true, http.MethodDelete, "/api/v1/logbook-types/"+radio, "", 204)

	kept := e.json(true, http.MethodPatch, path+"/"+id, `{"text":"Called back"}`, 200)
	if kept["logbook_type_id"] != radio {
		t.Fatalf("text block after deleting its type %v", kept)
	}

	e.json(true, http.MethodDelete, path+"/"+id, "", 204)
	e.json(true, http.MethodGet, path+"/"+id, "", 404)
}
