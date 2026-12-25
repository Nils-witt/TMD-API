package http_test

import (
	"net/http"
	"testing"

	"nilswitt.dev/tmd-api/internal/testutil"
)

const (
	pathWMTSLayers = "/api/v1/wmts-layers"
	// wmtsLayerRest are the fields of a layer beside its name and tile_url.
	wmtsLayerRest = `"capabilities_url":"https://maps.example.org/wmts?REQUEST=GetCapabilities","layer":"roads","tile_size":256,` +
		`"min_zoom":0,"max_zoom":18,"bounds":{"west":5.5,"south":47,"east":15.5,"north":55.5}`
	wmtsTiles     = `"tile_url":"https://maps.example.org/roads/EPSG:3857:{z}/{y}/{x}.png"`
	wmtsLayerBody = `{"name":"Roads",` + wmtsTiles + `,` + wmtsLayerRest + `}`
)

func TestWMTSLayerEndpoints(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)

	wantDetail(t, e.json(false, http.MethodPost, pathWMTSLayers, wmtsLayerBody, 403), "needs permission")

	created := e.json(true, http.MethodPost, pathWMTSLayers, wmtsLayerBody, 201)
	id := testutil.As[string](t, created["id"])

	if b := testutil.As[map[string]any](t, created["bounds"]); b["west"] != 5.5 || b["north"] != 55.5 {
		t.Errorf("bounds %v", b)
	}

	if created["tile_url"] != "https://maps.example.org/roads/EPSG:3857:{z}/{y}/{x}.png" || created["description"] != "" {
		t.Errorf("created %v", created)
	}

	wantDetail(t, e.json(true, http.MethodPost, pathWMTSLayers, `{"name":"roads",`+wmtsTiles+`,`+wmtsLayerRest+`}`, 409), "already exists")

	// Every caller may read them.
	list := e.json(false, http.MethodGet, pathWMTSLayers, "", 200)
	if got := testutil.As[[]any](t, list["wmts_layers"]); len(got) != 1 {
		t.Errorf("list %v", list)
	}

	path := pathWMTSLayers + "/" + id
	// PUT needs every field, a patch only those it changes.
	wantDetail(t, e.json(true, http.MethodPut, path, wmtsLayerBody, 400), "is required")

	patched := e.json(true, http.MethodPatch, path, `{"max_zoom":20,"attribution":"© Example"}`, 200)
	if patched["max_zoom"] != 20.0 || patched["attribution"] != "© Example" || patched[fieldName] != "Roads" {
		t.Errorf("patched %v", patched)
	}

	// Some servers name their zoom levels 00, 01, ...
	e.json(true, http.MethodPatch, path, `{"tile_url":"https://maps.example.org/{zz}/{y}/{x}.png"}`, 200)

	e.json(false, http.MethodDelete, path, "", 403)
	e.json(true, http.MethodDelete, path, "", 204)
	e.json(false, http.MethodGet, path, "", 404)
}

func TestWMTSLayerValidation(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)
	id := testutil.As[string](t, e.json(true, http.MethodPost, pathWMTSLayers, wmtsLayerBody, 201)["id"])

	for _, tc := range []struct{ name, patch, want string }{
		{"blank name", `{"name":" "}`, "name must not be blank"},
		{"blank layer", `{"layer":""}`, "layer must not be blank"},
		{"plain http", `{"tile_url":"http://maps.example.org/{z}/{y}/{x}.png"}`, "tile_url must be an absolute https URL"},
		{"credentials", `{"capabilities_url":"https://u:p@maps.example.org/wmts"}`, "capabilities_url must be an absolute https URL"},
		{"no placeholder", `{"tile_url":"https://maps.example.org/{z}/{x}.png"}`, "tile_url must contain"},
		{"no zoom", `{"tile_url":"https://maps.example.org/{y}/{x}.png"}`, "tile_url must contain"},
		{"tile size", `{"tile_size":300}`, "tile_size must be"},
		{"zoom order", `{"min_zoom":19}`, "min_zoom and max_zoom"},
		{"zoom range", `{"max_zoom":25}`, "min_zoom and max_zoom"},
		{"bounds order", `{"bounds":{"west":10,"south":0,"east":5,"north":1}}`, "bounds must be"},
		{"bounds range", `{"bounds":{"west":0,"south":-91,"east":5,"north":1}}`, "bounds must be"},
		{"bounds incomplete", `{"bounds":{"west":0,"south":1,"east":5}}`, "bounds needs"},
		{"bounds null", `{"bounds":null}`, "bounds needs"},
	} {
		wantDetail(t, e.json(true, http.MethodPatch, pathWMTSLayers+"/"+id, tc.patch, 400), tc.want)
	}
}
