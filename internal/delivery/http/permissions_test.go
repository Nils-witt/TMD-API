package http_test

import (
	"net/http"
	"testing"
)

func TestGroupPermissionEndpoints(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)
	// Import svc-backup (groups services and backup) via its certificate.
	e.json(false, http.MethodGet, "/api/v1/whoami", "", 200)
	path := "/api/v1/groups/" + backupID + "/permissions"

	// Admin only.
	e.json(false, http.MethodGet, "/api/v1/permissions", "", 403)
	e.json(false, http.MethodGet, path, "", 403)
	e.json(false, http.MethodPut, path, `{"permissions":[]}`, 403)

	catalog := e.json(true, http.MethodGet, "/api/v1/permissions", "", 200)["permissions"].([]any)
	if len(catalog) != 3 || catalog[0].(map[string]any)["name"] != "missions.closed.search" ||
		catalog[1].(map[string]any)["name"] != "missions.closed.details" ||
		catalog[2].(map[string]any)["name"] != "missions.closed.view" {
		t.Errorf("catalog %v", catalog)
	}

	if got := e.json(true, http.MethodGet, path, "", 200)["permissions"].([]any); len(got) != 0 {
		t.Errorf("initial permissions %v", got)
	}
	e.json(true, http.MethodGet, "/api/v1/groups/"+missingID+"/permissions", "", 404)
	e.json(true, http.MethodGet, "/api/v1/groups/not-a-uuid/permissions", "", 404)
	e.json(true, http.MethodPut, "/api/v1/groups/"+missingID+"/permissions", `{"permissions":[]}`, 404)
	wantDetail(t, e.json(true, http.MethodPut, path, `{"permissions":["admin"]}`, 400), `unknown permission "admin"`)
	wantDetail(t, e.json(true, http.MethodPut, path, `{}`, 400), "permissions is required")

	// Without the permission svc-backup cannot list historic missions.
	e.json(false, http.MethodGet, "/api/v1/missions?historic=true", "", 403)

	got := e.json(true, http.MethodPut, path,
		`{"permissions":["missions.closed.view","missions.closed.search","missions.closed.view"]}`, 200)["permissions"].([]any)
	if len(got) != 2 || got[0] != "missions.closed.search" || got[1] != "missions.closed.view" {
		t.Errorf("replaced permissions %v", got)
	}
	if got := e.json(true, http.MethodGet, path, "", 200)["permissions"].([]any); len(got) != 2 {
		t.Errorf("stored permissions %v", got)
	}
	who := e.json(false, http.MethodGet, "/api/v1/whoami", "", 200)["permissions"].([]any)
	// view implies details.
	if len(who) != 3 || who[0] != "missions.closed.details" || who[1] != "missions.closed.search" || who[2] != "missions.closed.view" {
		t.Errorf("whoami permissions %v", who)
	}
	e.json(false, http.MethodGet, "/api/v1/missions?historic=true", "", 200)

	// The view permission implies details and search.
	e.json(true, http.MethodPut, path, `{"permissions":["missions.closed.view"]}`, 200)
	if who := e.json(false, http.MethodGet, "/api/v1/whoami", "", 200)["permissions"].([]any); len(who) != 3 {
		t.Errorf("whoami with view only %v", who)
	}
	e.json(true, http.MethodPut, path, `{"permissions":[]}`, 200)
	e.json(false, http.MethodGet, "/api/v1/missions?historic=true", "", 403)
}
