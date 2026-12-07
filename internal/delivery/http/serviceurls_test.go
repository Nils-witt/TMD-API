package http_test

import (
	"net/http"
	"testing"
)

func TestServiceURLsEndpoints(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)

	const path = "/api/v1/service-urls"

	// Before the first change: all empty, no metadata.
	initial := e.json(false, http.MethodGet, path, "", 200)
	for _, k := range []string{"address_url", "mtls_address_url", "tiles_url", "mtls_tiles_url"} {
		if initial[k] != "" {
			t.Errorf("initial %s = %v", k, initial[k])
		}
	}

	if _, ok := initial["created_at"]; ok {
		t.Errorf("initial URLs carry metadata: %v", initial)
	}

	const body = `{"address_url":" https://address.example/ ","mtls_address_url":"","tiles_url":"https://tiles.example/base//","mtls_tiles_url":"http://localhost:8085"}`
	e.json(false, http.MethodPut, path, body, 403)
	wantDetail(t, e.json(true, http.MethodPut, path, `{"address_url":""}`, 400), "is required")

	for _, bad := range []string{
		`"http://tiles.example"`, `"https://user:pw@tiles.example"`, `"https://tiles.example?x=1"`,
		`"https://tiles.example#a"`, `"tiles.example"`, `"/maps"`,
	} {
		e.json(true, http.MethodPatch, path, `{"tiles_url":`+bad+`}`, 400)
	}

	wantDetail(t, e.json(true, http.MethodPatch, path, `{"x":1}`, 400), "unknown field")

	// Trimmed, without trailing slashes.
	put := e.json(true, http.MethodPut, path, body, 200)

	want := map[string]string{
		"address_url": "https://address.example", "mtls_address_url": "",
		"tiles_url": "https://tiles.example/base", "mtls_tiles_url": "http://localhost:8085",
	}
	for k, v := range want {
		if put[k] != v {
			t.Errorf("put %s = %v, want %q", k, put[k], v)
		}
	}

	if put["updated_by"] != userJDoe {
		t.Errorf("put %v", put)
	}

	// Every caller reads them; a patch changes only its fields, null clears.
	got := e.json(false, http.MethodGet, path, "", 200)
	if got["tiles_url"] != "https://tiles.example/base" {
		t.Errorf("read back %v", got)
	}

	got = e.json(true, http.MethodPatch, path, `{"address_url":null,"mtls_tiles_url":"https://mtls.tiles.example"}`, 200)
	if got["address_url"] != "" || got["mtls_tiles_url"] != "https://mtls.tiles.example" || got["tiles_url"] != "https://tiles.example/base" {
		t.Errorf("patched %v", got)
	}
}
