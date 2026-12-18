package http_test

import (
	"net/http"
	"slices"
	"testing"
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
