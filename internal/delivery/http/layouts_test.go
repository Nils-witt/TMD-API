package http_test

import (
	"net/http"
	"testing"
)

func TestLayoutEndpoints(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)

	const monitors = `[{"id":"main","name":"Main","x":0,"y":0,"width":16,"height":9,"widgets":[{"i":"a","widget":"MissionsList"}]}]`

	if v := e.json(false, http.MethodGet, "/api/v1/layouts", "", 200); len(v["layouts"].([]any)) != 0 {
		t.Fatalf("initial layouts %v", v)
	}

	// Validation.
	wantDetail(t, e.json(false, http.MethodPost, "/api/v1/layouts", `{"name":"x"}`, 400), "monitors is required")
	wantDetail(t, e.json(false, http.MethodPost, "/api/v1/layouts", `{"name":"x","monitors":[]}`, 400), "monitors must not be empty")
	wantDetail(t, e.json(false, http.MethodPost, "/api/v1/layouts", `{"name":"x","monitors":{}}`, 400), "array of objects")
	wantDetail(t, e.json(false, http.MethodPost, "/api/v1/layouts", `{"name":"x","monitors":[{"id":"a","widgets":[]},{"id":"a","widgets":[]}]}`, 400), "unique")
	wantDetail(t, e.json(false, http.MethodPost, "/api/v1/layouts", `{"name":"x","monitors":[{"id":"a"}]}`, 400), "widgets must be an array")
	wantDetail(t, e.json(false, http.MethodPost, "/api/v1/layouts", `{"name":"x","monitors":`+monitors+`,"channels":[{"monitors":["nope"]}]}`, 400), "unknown monitor")
	wantDetail(t, e.json(false, http.MethodPost, "/api/v1/layouts", `{"name":"x","scope":"team","monitors":`+monitors+`}`, 400), "scope")
	wantDetail(t, e.json(false, http.MethodPost, "/api/v1/layouts", `{"name":" ","monitors":`+monitors+`}`, 400), "blank")

	// Only the admin group writes global layouts.
	wantDetail(t, e.json(false, http.MethodPost, "/api/v1/layouts", `{"name":"Ops","scope":"global","monitors":`+monitors+`}`, 403), "admin group")
	global := e.json(true, http.MethodPost, "/api/v1/layouts", `{"name":"Ops","scope":"global","monitors":`+monitors+`}`, 201)
	globalID := global["id"].(string)
	if global["owner"] != nil || global["scope"] != "global" || len(global["channels"].([]any)) != 0 || global["created_by"] != "jdoe" {
		t.Fatalf("global %v", global)
	}

	// A user layout is the caller's; others do not see it.
	mine := e.json(false, http.MethodPost, "/api/v1/layouts", `{"name":"Mine","monitors":`+monitors+`,"channels":[{"id":"c","monitors":["main"],"events":["selection"]}]}`, 201)
	mineID := mine["id"].(string)
	if mine["owner"] != "svc-backup" || mine["scope"] != "user" {
		t.Fatalf("mine %v", mine)
	}
	if n := len(e.json(false, http.MethodGet, "/api/v1/layouts", "", 200)["layouts"].([]any)); n != 2 {
		t.Errorf("svc-backup sees %d layouts, want 2", n)
	}
	if n := len(e.json(true, http.MethodGet, "/api/v1/layouts", "", 200)["layouts"].([]any)); n != 1 {
		t.Errorf("jdoe sees %d layouts, want 1", n)
	}
	e.json(true, http.MethodGet, "/api/v1/layouts/"+mineID, "", 404)
	e.json(true, http.MethodPatch, "/api/v1/layouts/"+mineID, `{"name":"Taken"}`, 404)
	e.json(true, http.MethodDelete, "/api/v1/layouts/"+mineID, "", 404)

	// Updates: the scope may be echoed but not changed.
	e.json(false, http.MethodPatch, "/api/v1/layouts/"+globalID, `{"name":"Mine now"}`, 403)
	wantDetail(t, e.json(false, http.MethodPatch, "/api/v1/layouts/"+mineID, `{"scope":"global"}`, 403), "admin group")
	if v := e.json(false, http.MethodPatch, "/api/v1/layouts/"+mineID, `{"name":"Renamed","scope":"user","owner":"x"}`, 200); v["name"] != "Renamed" || v["scope"] != "user" || v["owner"] != "svc-backup" {
		t.Errorf("patched %v", v)
	}
	wantDetail(t, e.json(false, http.MethodPut, "/api/v1/layouts/"+mineID, `{"name":"x","monitors":`+monitors+`}`, 400), "channels is required")
	if v := e.json(true, http.MethodPut, "/api/v1/layouts/"+globalID, `{"name":"Ops 2","monitors":`+monitors+`,"channels":[]}`, 200); v["name"] != "Ops 2" {
		t.Errorf("put %v", v)
	}

	// Admins make their layouts global, usable by everyone, and back.
	adminOwn := e.json(true, http.MethodPost, "/api/v1/layouts", `{"name":"Draft","monitors":`+monitors+`}`, 201)
	adminOwnID := adminOwn["id"].(string)
	e.json(false, http.MethodGet, "/api/v1/layouts/"+adminOwnID, "", 404)
	wantDetail(t, e.json(true, http.MethodPatch, "/api/v1/layouts/"+adminOwnID, `{"scope":"team"}`, 400), "scope")
	if v := e.json(true, http.MethodPatch, "/api/v1/layouts/"+adminOwnID, `{"scope":"global"}`, 200); v["scope"] != "global" || v["owner"] != nil {
		t.Errorf("made global %v", v)
	}
	if v := e.json(false, http.MethodGet, "/api/v1/layouts/"+adminOwnID, "", 200); v["scope"] != "global" {
		t.Errorf("svc-backup sees %v", v)
	}
	e.json(false, http.MethodPatch, "/api/v1/layouts/"+adminOwnID, `{"scope":"user"}`, 403)
	e.json(false, http.MethodPut, "/api/v1/me/preferences", `{"default_layout_id":"`+adminOwnID+`"}`, 200)
	if v := e.json(true, http.MethodPut, "/api/v1/layouts/"+adminOwnID, `{"name":"Draft","scope":"user","monitors":`+monitors+`,"channels":[]}`, 200); v["owner"] != "jdoe" {
		t.Errorf("made personal %v", v)
	}
	e.json(false, http.MethodGet, "/api/v1/layouts/"+adminOwnID, "", 404)
	if v := e.json(false, http.MethodGet, "/api/v1/me/preferences", "", 200); v["default_layout_id"] != nil {
		t.Errorf("preferences naming a layout made personal %v", v)
	}
	e.json(true, http.MethodDelete, "/api/v1/layouts/"+adminOwnID, "", 204)

	// Preferences: the default layout must be visible to the caller.
	if v := e.json(false, http.MethodGet, "/api/v1/me/preferences", "", 200); v["default_layout_id"] != nil {
		t.Errorf("initial preferences %v", v)
	}
	wantDetail(t, e.json(true, http.MethodPut, "/api/v1/me/preferences", `{"default_layout_id":"`+mineID+`"}`, 422), "does not exist")
	wantDetail(t, e.json(true, http.MethodPut, "/api/v1/me/preferences", `{"default_layout_id":"`+missingID+`"}`, 422), "does not exist")
	wantDetail(t, e.json(true, http.MethodPut, "/api/v1/me/preferences", `{}`, 400), "default_layout_id is required")
	e.json(true, http.MethodPut, "/api/v1/me/preferences", `{"default_layout_id":"`+globalID+`"}`, 200)
	if v := e.json(false, http.MethodPatch, "/api/v1/me/preferences", `{"default_layout_id":"`+mineID+`"}`, 200); v["default_layout_id"] != mineID {
		t.Errorf("set preferences %v", v)
	}
	if v := e.json(true, http.MethodGet, "/api/v1/me/preferences", "", 200); v["default_layout_id"] != globalID {
		t.Errorf("jdoe preferences %v", v)
	}

	// A deleted default reads as the built-in layout.
	e.json(false, http.MethodDelete, "/api/v1/layouts/"+globalID, "", 403)
	e.json(true, http.MethodDelete, "/api/v1/layouts/"+globalID, "", 204)
	e.json(true, http.MethodGet, "/api/v1/layouts/"+globalID, "", 404)
	if v := e.json(true, http.MethodGet, "/api/v1/me/preferences", "", 200); v["default_layout_id"] != nil {
		t.Errorf("preferences after delete %v", v)
	}
	if v := e.json(false, http.MethodPut, "/api/v1/me/preferences", `{"default_layout_id":null}`, 200); v["default_layout_id"] != nil {
		t.Errorf("cleared preferences %v", v)
	}
	e.json(false, http.MethodDelete, "/api/v1/layouts/"+mineID, "", 204)
}
