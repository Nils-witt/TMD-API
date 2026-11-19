package http_test

import (
	"fmt"
	"net/http"
	"testing"
)

func TestGroupPermissionEndpoints(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)
	// Import svc-backup (groups services and backup) via its certificate.
	e.json(false, http.MethodGet, "/api/v1/whoami", "", 200)
	path := "/api/v1/groups/" + backupID + "/permissions"

	// The catalog is readable by everyone, granting is admin only.
	catalog := e.json(false, http.MethodGet, "/api/v1/permissions", "", 200)["permissions"].([]any)
	first := catalog[0].(map[string]any)
	if len(catalog) < 20 || first["name"] != "missions.view" || first["kind"] != "functional" || first["area"] != "missions" {
		t.Errorf("catalog %v", catalog)
	}
	e.json(false, http.MethodGet, path, "", 403)
	e.json(false, http.MethodPut, path, `{"permissions":[]}`, 403)

	if got := e.json(true, http.MethodGet, path, "", 200)["permissions"].([]any); len(got) != 0 {
		t.Errorf("initial permissions %v", got)
	}
	e.json(true, http.MethodGet, "/api/v1/groups/"+missingID+"/permissions", "", 404)
	e.json(true, http.MethodGet, "/api/v1/groups/not-a-uuid/permissions", "", 404)
	e.json(true, http.MethodPut, "/api/v1/groups/"+missingID+"/permissions", `{"permissions":[]}`, 404)
	wantDetail(t, e.json(true, http.MethodPut, path, `{"permissions":["admin"]}`, 400), `unknown permission "admin"`)
	wantDetail(t, e.json(true, http.MethodPut, path, `{"permissions":["missions.view"]}`, 400), "functional permission")
	wantDetail(t, e.json(true, http.MethodPut, path, `{}`, 400), "permissions is required")

	// Without the permission svc-backup cannot list historic missions.
	wantDetail(t, e.json(false, http.MethodGet, "/api/v1/missions?historic=true", "", 403), "missions.history.search")

	got := e.json(true, http.MethodPut, path,
		`{"permissions":["missions.history.view","missions.history.search","missions.history.view"]}`, 200)["permissions"].([]any)
	if len(got) != 2 || got[0] != "missions.history.search" || got[1] != "missions.history.view" {
		t.Errorf("replaced permissions %v", got)
	}
	who := e.json(false, http.MethodGet, "/api/v1/whoami", "", 200)["permissions"].(map[string]any)["personal"].([]any)
	// view implies details and search.
	if len(who) != 3 || who[0] != "missions.history.details" || who[1] != "missions.history.search" || who[2] != "missions.history.view" {
		t.Errorf("whoami permissions %v", who)
	}
	e.json(false, http.MethodGet, "/api/v1/missions?historic=true", "", 200)

	// Historic permissions need the session's function to grant
	// missions.view: without a session they have no effect.
	who = e.json(false, http.MethodGet, "/api/v1/whoami", "", 200, sessionHeader, "")["permissions"].(map[string]any)["personal"].([]any)
	if len(who) != 0 {
		t.Errorf("whoami without a session %v", who)
	}

	e.json(true, http.MethodPut, path, `{"permissions":[]}`, 200)
	e.json(false, http.MethodGet, "/api/v1/missions?historic=true", "", 403)

	// Users get personal permissions directly too.
	userPath := "/api/v1/users/" + svcID + "/permissions"
	e.json(false, http.MethodPut, userPath, `{"permissions":[]}`, 403)
	e.json(true, http.MethodGet, "/api/v1/users/"+missingID+"/permissions", "", 404)
	wantDetail(t, e.json(true, http.MethodPut, userPath, `{"permissions":["units.view"]}`, 400), "functional permission")
	if got := e.json(true, http.MethodPut, userPath, `{"permissions":["workflows.view"]}`, 200)["permissions"].([]any); len(got) != 1 {
		t.Errorf("user permissions %v", got)
	}
	e.json(false, http.MethodGet, "/api/v1/workflows", "", 200)
	e.json(false, http.MethodPost, "/api/v1/workflows", `{}`, 403)
}

func TestUserFunctionEndpoints(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)
	e.json(false, http.MethodGet, "/api/v1/whoami", "", 200)

	e.json(false, http.MethodGet, "/api/v1/user-functions", "", 403)
	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/user-functions", `{"name":"All permissions"}`, 400), "reserved")
	fn := e.json(true, http.MethodPost, "/api/v1/user-functions", `{"name":"Medic","description":"Patients only"}`, 201)
	id := fn["id"].(string)
	fnPath := "/api/v1/user-functions/" + id
	e.json(true, http.MethodPost, "/api/v1/user-functions", `{"name":"medic"}`, 409)
	wantDetail(t, e.json(true, http.MethodPut, fnPath+"/permissions", `{"permissions":["workflows.view"]}`, 400), "personal permission")
	if v := e.json(true, http.MethodPut, fnPath+"/permissions", `{"permissions":["patients.edit"]}`, 200); len(v["permissions"].([]any)) != 1 {
		t.Errorf("permissions %v", v)
	}
	e.json(true, http.MethodPut, fnPath+"/groups", `{"groups":["`+missingID+`"]}`, 422)
	e.json(true, http.MethodPut, fnPath+"/groups", `{"groups":["`+backupID+`"]}`, 200)
	if v := e.json(true, http.MethodPatch, fnPath, `{"name":"Paramedic"}`, 200); v["name"] != "Paramedic" || v["description"] != "Patients only" {
		t.Errorf("patched %v", v)
	}
	if v := e.json(true, http.MethodGet, fnPath, "", 200); len(v["views"].([]any)) != 2 || len(v["responsive_pages"].([]any)) != 4 {
		t.Errorf("default views %v", v)
	}
	wantDetail(t, e.json(true, http.MethodPut, fnPath+"/views", `{"views":[],"responsive_pages":[]}`, 400), "at least one view")
	wantDetail(t, e.json(true, http.MethodPut, fnPath+"/views", `{"views":["responsive"],"responsive_pages":["admin"]}`, 400), "unknown responsive page")
	e.json(true, http.MethodPut, fnPath+"/views", `{"views":["responsive"]}`, 400)
	if v := e.json(true, http.MethodPut, fnPath+"/views", `{"views":["responsive","responsive"],"responsive_pages":["map","missions"]}`, 200); fmt.Sprint(v["views"], v["responsive_pages"]) != "[responsive] [missions map]" {
		t.Errorf("views %v", v)
	}

	// svc-backup (group backup) may now choose it.
	choices := e.json(false, http.MethodGet, "/api/v1/me/functions", "", 200)
	if fns := choices["functions"].([]any); len(fns) != 2 {
		t.Errorf("choices %v", choices)
	}
	if scopes := choices["scopes"].([]any); len(scopes) != 1 || scopes[0].(map[string]any)["name"] != "Global" {
		t.Errorf("scopes %v", choices)
	}
	sess := e.startSession(false, id, "")
	e.json(false, http.MethodGet, "/api/v1/patients", "", 200, sessionHeader, sess)
	if v := e.json(false, http.MethodGet, "/api/v1/whoami", "", 200, sessionHeader, sess)["views"]; fmt.Sprint(v) != "map[desktop:false responsive:true responsive_pages:[missions map]]" {
		t.Errorf("whoami views %v", v)
	}
	if v := e.json(false, http.MethodGet, "/api/v1/whoami", "", 200, sessionHeader, "")["views"]; v != nil {
		t.Errorf("whoami views without a session %v", v)
	}
	e.json(false, http.MethodGet, "/api/v1/missions", "", 403, sessionHeader, sess)

	// The admin's choices start with All permissions.
	if fns := e.json(true, http.MethodGet, "/api/v1/me/functions", "", 200)["functions"].([]any); fns[0].(map[string]any)["id"] != "all" {
		t.Errorf("admin choices %v", fns)
	}
	// No one else may work as it.
	e.json(false, http.MethodPost, "/api/v1/sessions", `{"function":"all"}`, 403, sessionHeader, "")

	// Deleting the function ends its sessions.
	e.json(true, http.MethodDelete, fnPath, "", 204)
	v := e.json(false, http.MethodGet, "/api/v1/patients", "", 403, sessionHeader, sess)
	if v["type"] != "urn:universam:problem:session-ended" || v["reason"] != "function_revoked" {
		t.Errorf("after deleting the function %v", v)
	}
	e.json(true, http.MethodGet, fnPath, "", 404)
}

func TestSessionEndpoints(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)
	scope := e.json(true, http.MethodPost, "/api/v1/scopes", `{"name":"Festival"}`, 201)["id"].(string)

	// Without a session, functional permissions are missing.
	v := e.json(false, http.MethodGet, "/api/v1/missions", "", 403, sessionHeader, "")
	if v["type"] != "urn:universam:problem:session-required" {
		t.Errorf("without a session %v", v)
	}
	wantDetail(t, e.json(false, http.MethodPost, "/api/v1/sessions", `{"function":"`+operatorFunctionID+`","scope":"`+missingID+`"}`, 422, sessionHeader, ""), "unknown scope")
	e.json(false, http.MethodPost, "/api/v1/sessions", `{}`, 400, sessionHeader, "")

	// A session in the Festival scope sees only its missions.
	festival := e.startSession(false, operatorFunctionID, scope)
	m := e.json(false, http.MethodPost, "/api/v1/missions", `{"occurred_event":"Stage"}`, 201, sessionHeader, festival)
	if m["scope"] != scope {
		t.Errorf("mission %v", m)
	}
	e.json(false, http.MethodPost, "/api/v1/missions", `{"occurred_event":"Elsewhere"}`, 201)
	if list := e.json(false, http.MethodGet, "/api/v1/missions", "", 200, sessionHeader, festival)["missions"].([]any); len(list) != 1 {
		t.Errorf("festival missions %v", list)
	}
	if list := e.json(false, http.MethodGet, "/api/v1/missions", "", 200)["missions"].([]any); len(list) != 1 {
		t.Errorf("global missions %v", list)
	}
	e.json(false, http.MethodGet, "/api/v1/missions/"+m["id"].(string), "", 404)

	// A session sees the sessions in its own scope only.
	admin := e.startSession(true, "all", scope)
	peers := e.json(false, http.MethodGet, "/api/v1/sessions/current/scope", "", 200, sessionHeader, festival)["sessions"].([]any)
	if len(peers) != 2 {
		t.Fatalf("festival peers %v", peers)
	}
	for _, p := range peers {
		p := p.(map[string]any)
		if _, leaked := p["id"]; leaked {
			t.Errorf("peer with session ID %v", p)
		}
		if own := p["username"] == "svc-backup"; p["own"] != own {
			t.Errorf("peer own flag %v", p)
		}
	}
	if list := e.json(false, http.MethodGet, "/api/v1/sessions/current/scope", "", 200)["sessions"].([]any); len(list) != 2 {
		t.Errorf("global peers %v", list)
	}
	e.json(false, http.MethodGet, "/api/v1/sessions/current/scope", "", 403, sessionHeader, "")
	e.json(true, http.MethodDelete, "/api/v1/sessions/current", "", 204, sessionHeader, admin)

	// Switching ends the old session.
	sw := e.json(false, http.MethodPatch, "/api/v1/sessions/current", `{"function":"`+operatorFunctionID+`"}`, 200, sessionHeader, festival)
	next := sw["session"].(map[string]any)
	if next["scope"].(map[string]any)["name"] != "Global" || sw["whoami"].(map[string]any)["session"] == nil {
		t.Errorf("switched %v", sw)
	}
	if v := e.json(false, http.MethodGet, "/api/v1/whoami", "", 403, sessionHeader, festival); v["reason"] != "switched" {
		t.Errorf("old session %v", v)
	}
	e.json(false, http.MethodGet, "/api/v1/whoami", "", 200, sessionHeader, next["id"].(string))

	// Sessions belong to their user.
	if v := e.json(true, http.MethodGet, "/api/v1/whoami", "", 403, sessionHeader, next["id"].(string)); v["reason"] != "invalid" {
		t.Errorf("foreign session %v", v)
	}
	if list := e.json(false, http.MethodGet, "/api/v1/me/sessions", "", 200)["sessions"].([]any); len(list) != 2 {
		t.Errorf("own sessions %v", list)
	}
	e.json(false, http.MethodGet, "/api/v1/sessions", "", 403)
	if list := e.json(true, http.MethodGet, "/api/v1/sessions", "", 200)["sessions"].([]any); len(list) != 3 {
		t.Errorf("all sessions %v", list)
	}

	// An admin ends any session; Log Out ends the own one.
	e.json(true, http.MethodDelete, "/api/v1/sessions/"+next["id"].(string), "", 204)
	if v := e.json(false, http.MethodGet, "/api/v1/whoami", "", 403, sessionHeader, next["id"].(string)); v["reason"] != "admin" {
		t.Errorf("ended by an admin %v", v)
	}
	e.json(false, http.MethodDelete, "/api/v1/sessions/current", "", 204)
	if v := e.json(false, http.MethodGet, "/api/v1/whoami", "", 403); v["reason"] != "logout" {
		t.Errorf("logged out %v", v)
	}
}
