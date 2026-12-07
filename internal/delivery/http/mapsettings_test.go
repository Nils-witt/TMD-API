package http_test

import (
	"net/http"
	"slices"
	"testing"
)

func TestMapSettingsEndpoints(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)

	overlays := func(m map[string]any) []string {
		t.Helper()

		raw, ok := m["default_overlays"].([]any)
		if !ok {
			t.Fatalf("default_overlays missing in %v", m)
		}

		out := make([]string, len(raw))
		for i, v := range raw {
			out[i], _ = v.(string)
		}

		return out
	}

	// Before the first change: no defaults, no metadata.
	initial := e.json(false, http.MethodGet, "/api/v1/map-settings", "", 200)
	if got := overlays(initial); len(got) != 0 {
		t.Fatalf("initial overlays %v", got)
	}

	if _, ok := initial["created_at"]; ok {
		t.Errorf("initial settings carry metadata: %v", initial)
	}

	const body = `{"default_overlays":[" a ","b","a"]}`
	wantDetail(t, e.json(false, http.MethodPut, "/api/v1/map-settings", body, 403), "needs permission")
	wantDetail(t, e.json(true, http.MethodPut, "/api/v1/map-settings", `{}`, 400), "default_overlays is required")
	wantDetail(t, e.json(true, http.MethodPut, "/api/v1/map-settings", `{"default_overlays":["a",""]}`, 400), "blank")
	wantDetail(t, e.json(true, http.MethodPut, "/api/v1/map-settings", `{"default_overlays":"a"}`, 400), "array")
	wantDetail(t, e.json(true, http.MethodPut, "/api/v1/map-settings", `{"default_overlays":[],"x":1}`, 400), "unknown field")

	// Trimmed and deduplicated, in order.
	put := e.json(true, http.MethodPut, "/api/v1/map-settings", body, 200)
	if got := overlays(put); !slices.Equal(got, []string{"a", "b"}) {
		t.Errorf("put overlays %v", got)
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

	if got := overlays(e.json(true, http.MethodPatch, "/api/v1/map-settings", `{"default_overlays":null}`, 200)); len(got) != 0 {
		t.Errorf("cleared %v", got)
	}
}
