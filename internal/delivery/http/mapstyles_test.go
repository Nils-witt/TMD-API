package http_test

import (
	"net/http"
	"testing"

	"github.com/nils-witt/universal-go-api/internal/testutil"
)

func TestMapStyleEndpoints(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)

	// The migration seeds the basemap.de styles, the color one the default.
	list := e.json(false, http.MethodGet, "/api/v1/map-styles", "", 200)
	seeded, _ := list["map_styles"].([]any)
	defaults := 0

	for _, s := range seeded {
		if testutil.As[map[string]any](t, s)["is_default"] == true {
			defaults++
		}
	}

	if len(seeded) != 3 || defaults != 1 {
		t.Fatalf("seeded styles %v", list)
	}

	const body = `{"name":"Topo","url":"https://tiles.example.org/style.json","is_default":true}`
	wantDetail(t, e.json(false, http.MethodPost, "/api/v1/map-styles", body, 403), "needs permission")
	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/map-styles", `{"name":"x","url":"http://tiles.example.org/s.json"}`, 400), "https")
	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/map-styles", `{"name":"x","url":"https://u:p@tiles.example.org/s.json"}`, 400), "https")
	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/map-styles", `{"name":"x"}`, 400), "url is required")
	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/map-styles", `{"name":"basemap.de color","url":"https://a.example/s.json"}`, 409), "already exists")

	// A new default replaces the previous one.
	topo := e.json(true, http.MethodPost, "/api/v1/map-styles", body, 201)

	id, _ := topo["id"].(string)
	if topo["is_default"] != true || topo["created_by"] != userJDoe {
		t.Fatalf("created %v", topo)
	}

	countDefaults := func() (n int, defaultID string) {
		t.Helper()

		for _, s := range testutil.As[[]any](t, e.json(false, http.MethodGet, "/api/v1/map-styles", "", 200)["map_styles"]) {
			if m := testutil.As[map[string]any](t, s); m["is_default"] == true {
				n++
				defaultID, _ = m["id"].(string)
			}
		}

		return n, defaultID
	}
	if n, d := countDefaults(); n != 1 || d != id {
		t.Errorf("defaults = %d (%s), want only %s", n, d, id)
	}

	// Making another the default clears this one.
	other := testutil.As[string](t, testutil.As[map[string]any](t, seeded[0])["id"])
	e.json(true, http.MethodPatch, "/api/v1/map-styles/"+other, `{"is_default":true}`, 200)

	if v := e.json(false, http.MethodGet, "/api/v1/map-styles/"+id, "", 200); v["is_default"] != false {
		t.Errorf("old default %v", v)
	}

	if n, d := countDefaults(); n != 1 || d != other {
		t.Errorf("defaults = %d (%s), want only %s", n, d, other)
	}

	// PUT needs every field.
	wantDetail(t, e.json(true, http.MethodPut, "/api/v1/map-styles/"+id, `{"name":"Topo","url":"https://a.example/s.json"}`, 400), "is_default is required")

	if v := e.json(true, http.MethodPut, "/api/v1/map-styles/"+id, `{"name":"Topo 2","url":" https://a.example/s.json ","is_default":false}`, 200); v[fieldName] != "Topo 2" || v["url"] != "https://a.example/s.json" {
		t.Errorf("put %v", v)
	}

	e.json(false, http.MethodDelete, "/api/v1/map-styles/"+id, "", 403)
	e.json(true, http.MethodDelete, "/api/v1/map-styles/"+id, "", 204)
	e.json(false, http.MethodGet, "/api/v1/map-styles/"+id, "", 404)
}
