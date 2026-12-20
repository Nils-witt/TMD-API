package http_test

import (
	"maps"
	"net/http"
	"slices"
	"testing"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/testutil"
)

func TestMapSettingsEndpoints(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)

	list := func(m map[string]any, key string) []string {
		t.Helper()

		raw, ok := m[key].([]any)
		if !ok {
			t.Fatalf("%s missing in %v", key, m)
		}

		out := make([]string, len(raw))
		for i, v := range raw {
			out[i], _ = v.(string)
		}

		return out
	}
	overlays := func(m map[string]any) []string { t.Helper(); return list(m, "default_overlays") }
	proposed := func(m map[string]any) []string { t.Helper(); return list(m, "proposed_downloads") }

	// Before the first change: no defaults, no metadata.
	initial := e.json(false, http.MethodGet, "/api/v1/map-settings", "", 200)
	if got := overlays(initial); len(got) != 0 {
		t.Fatalf("initial overlays %v", got)
	}

	if got := proposed(initial); len(got) != 0 {
		t.Fatalf("initial proposed downloads %v", got)
	}

	if _, ok := initial["created_at"]; ok {
		t.Errorf("initial settings carry metadata: %v", initial)
	}

	const body = `{"default_overlays":[" a ","b","a"],"proposed_downloads":["c"," b ","c"]}`
	wantDetail(t, e.json(false, http.MethodPut, "/api/v1/map-settings", body, 403), "needs permission")
	wantDetail(t, e.json(true, http.MethodPut, "/api/v1/map-settings", `{"proposed_downloads":[]}`, 400), "default_overlays is required")
	wantDetail(t, e.json(true, http.MethodPut, "/api/v1/map-settings", `{"default_overlays":[]}`, 400), "proposed_downloads is required")
	wantDetail(t, e.json(true, http.MethodPut, "/api/v1/map-settings", `{"default_overlays":["a",""],"proposed_downloads":[]}`, 400), "blank")
	wantDetail(t, e.json(true, http.MethodPut, "/api/v1/map-settings", `{"default_overlays":[],"proposed_downloads":["a",""]}`, 400), "proposed_downloads must not contain blank")
	wantDetail(t, e.json(true, http.MethodPut, "/api/v1/map-settings", `{"default_overlays":"a","proposed_downloads":[]}`, 400), "array")
	wantDetail(t, e.json(true, http.MethodPut, "/api/v1/map-settings", `{"default_overlays":[],"proposed_downloads":[],"x":1}`, 400), "unknown field")

	// Trimmed and deduplicated, in order.
	put := e.json(true, http.MethodPut, "/api/v1/map-settings", body, 200)
	if got := overlays(put); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("put overlays %v", got)
	}

	if got := proposed(put); !slices.Equal(got, []string{"c", "b"}) {
		t.Errorf("put proposed downloads %v", got)
	}

	if put["updated_by"] != userJDoe {
		t.Errorf("put %v", put)
	}

	if got := overlays(e.json(false, http.MethodGet, "/api/v1/map-settings", "", 200)); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("read back %v", got)
	}

	// A patch without the field changes nothing; null clears the list.
	if got := overlays(e.json(true, http.MethodPatch, "/api/v1/map-settings", `{}`, 200)); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("empty patch %v", got)
	}

	// A patch of one list keeps the other.
	cleared := e.json(true, http.MethodPatch, "/api/v1/map-settings", `{"default_overlays":null}`, 200)
	if got := overlays(cleared); len(got) != 0 {
		t.Errorf("cleared %v", got)
	}

	if got := proposed(cleared); !slices.Equal(got, []string{"c", "b"}) {
		t.Errorf("proposed downloads after clearing the overlays %v", got)
	}

	if got := proposed(e.json(true, http.MethodPatch, "/api/v1/map-settings", `{"proposed_downloads":["d"]}`, 200)); !slices.Equal(got, []string{"d"}) {
		t.Errorf("patched proposed downloads %v", got)
	}
}

// TestScopeMapSettingsEndpoints: a scope's default overlays replace the
// global ones for it and its sub scopes without their own.
func TestScopeMapSettingsEndpoints(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)

	list := func(m map[string]any, key string) []string {
		t.Helper()

		raw, ok := m[key].([]any)
		if !ok {
			t.Fatalf("%s missing in %v", key, m)
		}

		out := make([]string, len(raw))
		for i, v := range raw {
			out[i], _ = v.(string)
		}

		return out
	}
	effective := func(m map[string]any) []string { t.Helper(); return list(m, "effective_default_overlays") }

	e.json(true, http.MethodPatch, "/api/v1/map-settings", `{"default_overlays":["overlay-g"]}`, 200)
	north := testutil.As[string](t, e.json(true, http.MethodPost, "/api/v1/scopes", `{"name":"North"}`, 201)["id"])
	sub := testutil.As[string](t, e.json(true, http.MethodPost, "/api/v1/scopes", `{"name":"North 1","parent_id":"`+north+`"}`, 201)["id"])
	adminNorth := e.startSession(true, "all", north)
	adminSub := e.startSession(true, "all", sub)
	operatorNorth := e.startSession(false, operatorFunctionID, north)

	// Global's defaults are the map settings, changed only there.
	g := e.json(false, http.MethodGet, "/api/v1/scope-map-settings", "", 200)
	if g["source"] != domain.ScopeMapSourceGlobal || g["scope_id"] != nil || !slices.Equal(effective(g), []string{"overlay-g"}) {
		t.Errorf("global %v", g)
	}

	wantDetail(t, e.json(true, http.MethodPut, "/api/v1/scope-map-settings", `{"default_overlays":["a"],"default_view":null}`, 400), "map settings")

	// Inherited from the global settings until set.
	n := e.json(false, http.MethodGet, "/api/v1/scope-map-settings", "", 200, sessionHeader, operatorNorth)
	if n["source"] != domain.ScopeMapSourceGlobal || n["scope_id"] != north || n["default_overlays"] != nil || n["created_at"] != nil {
		t.Errorf("north before %v", n)
	}

	// The operator's function lacks maps.scope_overlays.
	wantDetail(t, e.json(false, http.MethodPut, "/api/v1/scope-map-settings", `{"default_overlays":["a"],"default_view":null}`, 403,
		sessionHeader, operatorNorth), "maps.scope_overlays")
	e.json(false, http.MethodDelete, "/api/v1/scope-map-settings", "", 403, sessionHeader, operatorNorth)
	wantDetail(t, e.json(true, http.MethodPut, "/api/v1/scope-map-settings", `{}`, 400, sessionHeader, adminNorth), "default_overlays is required")
	wantDetail(t, e.json(true, http.MethodPut, "/api/v1/scope-map-settings", `{"default_overlays":[""],"default_view":null}`, 400, sessionHeader, adminNorth), "blank")

	set := e.json(true, http.MethodPut, "/api/v1/scope-map-settings", `{"default_overlays":[" b ","a","b"],"default_view":null,"source":"x"}`, 200,
		sessionHeader, adminNorth)
	if set["source"] != domain.ScopeMapSourceScope || !slices.Equal(list(set, "default_overlays"), []string{"b", "a"}) ||
		!slices.Equal(effective(set), []string{"b", "a"}) || set["updated_by"] != userJDoe {
		t.Errorf("set %v", set)
	}

	// Every session of the scope reads them; the sub scope inherits them.
	if got := effective(e.json(false, http.MethodGet, "/api/v1/scope-map-settings", "", 200, sessionHeader, operatorNorth)); !slices.Equal(got, []string{"b", "a"}) {
		t.Errorf("operator reads %v", got)
	}

	s := e.json(true, http.MethodGet, "/api/v1/scope-map-settings", "", 200, sessionHeader, adminSub)
	if s["source"] != domain.ScopeMapSourceParent || s["source_scope_id"] != north || !slices.Equal(effective(s), []string{"b", "a"}) {
		t.Errorf("sub %v", s)
	}

	// An empty list is a setting of its own: no overlays.
	if got := effective(e.json(true, http.MethodPut, "/api/v1/scope-map-settings", `{"default_overlays":[],"default_view":null}`, 200, sessionHeader, adminSub)); len(got) != 0 {
		t.Errorf("sub without overlays %v", got)
	}

	// Clearing goes back to inheriting; clearing again changes nothing.
	for range 2 {
		c := e.json(true, http.MethodDelete, "/api/v1/scope-map-settings", "", 200, sessionHeader, adminNorth)
		if c["source"] != domain.ScopeMapSourceGlobal || c["default_overlays"] != nil || !slices.Equal(effective(c), []string{"overlay-g"}) {
			t.Errorf("cleared %v", c)
		}
	}
}

// TestScopeMapSettingsView: a scope's start view is inherited on its own,
// apart from its overlays.
func TestScopeMapSettingsView(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)

	north := testutil.As[string](t, e.json(true, http.MethodPost, "/api/v1/scopes", `{"name":"North"}`, 201)["id"])
	sub := testutil.As[string](t, e.json(true, http.MethodPost, "/api/v1/scopes", `{"name":"North 1","parent_id":"`+north+`"}`, 201)["id"])
	adminNorth := e.startSession(true, "all", north)
	adminSub := e.startSession(true, "all", sub)
	operatorNorth := e.startSession(false, operatorFunctionID, north)
	path := "/api/v1/scope-map-settings"

	g := e.json(false, http.MethodGet, path, "", 200)
	if g["view_source"] != domain.ScopeMapSourceNone || g["effective_default_view"] != nil || g["default_view"] != nil {
		t.Errorf("global %v", g)
	}

	wantDetail(t, e.json(false, http.MethodPatch, path, `{"default_view":{"latitude":1,"longitude":2,"zoom":3}}`, 403,
		sessionHeader, operatorNorth), "maps.scope_overlays")
	wantDetail(t, e.json(true, http.MethodPatch, path, `{"default_view":{"latitude":1,"zoom":3}}`, 400,
		sessionHeader, adminNorth), "latitude, longitude and zoom")
	wantDetail(t, e.json(true, http.MethodPatch, path, `{"default_view":{"latitude":91,"longitude":2,"zoom":3}}`, 400,
		sessionHeader, adminNorth), "latitude must be between")
	wantDetail(t, e.json(true, http.MethodPatch, path, `{"default_view":{"latitude":1,"longitude":2,"zoom":23}}`, 400,
		sessionHeader, adminNorth), "zoom must be between")
	wantDetail(t, e.json(true, http.MethodPut, path, `{"default_view":null}`, 400,
		sessionHeader, adminNorth), "default_overlays is required")

	// A view alone: the overlays stay inherited.
	n := e.json(true, http.MethodPatch, path, `{"default_view":{"latitude":53.55,"longitude":9.99,"zoom":11}}`, 200,
		sessionHeader, adminNorth)

	want := map[string]any{"latitude": 53.55, "longitude": 9.99, "zoom": 11.0}
	if n["view_source"] != domain.ScopeMapSourceScope || !maps.Equal(testutil.As[map[string]any](t, n["default_view"]), want) ||
		!maps.Equal(testutil.As[map[string]any](t, n["effective_default_view"]), want) ||
		n["default_overlays"] != nil || n["source"] != domain.ScopeMapSourceGlobal || n["created_at"] == nil {
		t.Errorf("north view %v", n)
	}

	// Overlays of its own keep the view.
	n = e.json(true, http.MethodPatch, path, `{"default_overlays":["a"]}`, 200, sessionHeader, adminNorth)
	if n["view_source"] != domain.ScopeMapSourceScope || n["source"] != domain.ScopeMapSourceScope {
		t.Errorf("north overlays %v", n)
	}

	// The sub scope takes the view, then its own overlays keep it inherited.
	s := e.json(true, http.MethodPatch, path, `{"default_overlays":[]}`, 200, sessionHeader, adminSub)
	if s["view_source"] != domain.ScopeMapSourceParent || s["view_source_scope_id"] != north || s["default_view"] != nil ||
		!maps.Equal(testutil.As[map[string]any](t, s["effective_default_view"]), want) || s["source"] != domain.ScopeMapSourceScope {
		t.Errorf("sub %v", s)
	}

	// Nulling the view inherits it again; the overlays stay.
	n = e.json(true, http.MethodPatch, path, `{"default_view":null}`, 200, sessionHeader, adminNorth)
	if n["view_source"] != domain.ScopeMapSourceNone || n["effective_default_view"] != nil || n["source"] != domain.ScopeMapSourceScope {
		t.Errorf("north view cleared %v", n)
	}

	// Nulling the overlays too leaves nothing of its own.
	n = e.json(true, http.MethodPatch, path, `{"default_overlays":null}`, 200, sessionHeader, adminNorth)
	if n["source"] != domain.ScopeMapSourceGlobal || n["created_at"] != nil {
		t.Errorf("north cleared %v", n)
	}
}
