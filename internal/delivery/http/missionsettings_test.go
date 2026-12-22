package http_test

import (
	"net/http"
	"slices"
	"testing"

	"nilswitt.dev/tmd-api/internal/testutil"
)

func TestMissionSettingsEndpoints(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)

	const path = "/api/v1/mission-settings"

	initial := e.json(false, http.MethodGet, path, "", 200)
	if got := testutil.As[[]any](t, initial["required_fields"]); len(got) != 0 {
		t.Fatalf("initially required %v", got)
	}

	if _, ok := initial["created_at"]; ok {
		t.Errorf("initial settings carry metadata: %v", initial)
	}

	const body = `{"required_fields":["address_city","callee","callee"]}`

	existing := testutil.As[string](t, e.json(true, http.MethodPost, "/api/v1/missions", `{"occurred_event":"Before"}`, 201)["id"])

	e.json(false, http.MethodPut, path, body, 403)
	wantDetail(t, e.json(true, http.MethodPut, path, `{}`, 400), "required_fields is required")
	wantDetail(t, e.json(true, http.MethodPut, path, `{"required_fields":["status"]}`, 400), "cannot be required")

	put := e.json(true, http.MethodPut, path, body, 200)
	if got := testutil.As[[]any](t, put["required_fields"]); !slices.Equal(got, []any{"callee", "address_city"}) {
		t.Errorf("required %v", got)
	}

	if _, ok := put["updated_at"]; !ok {
		t.Errorf("changed settings lack metadata: %v", put)
	}

	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/missions", `{"occurred_event":"Fire","callee":"Bob"}`, 400), "needs address_city")
	e.json(true, http.MethodPost, "/api/v1/missions", `{"occurred_event":"Fire","callee":"Bob","address_city":"Bonn"}`, 201)
	// Only creating is held to it.
	e.json(true, http.MethodPatch, "/api/v1/missions/"+existing, `{"occurred_event":"After"}`, 200)

	if got := testutil.As[[]any](t, e.json(true, http.MethodPut, path, `{"required_fields":[]}`, 200)["required_fields"]); len(got) != 0 {
		t.Errorf("cleared settings require %v", got)
	}

	e.json(true, http.MethodPost, "/api/v1/missions", `{"occurred_event":"Fire"}`, 201)
}
