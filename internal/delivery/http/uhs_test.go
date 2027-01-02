package http_test

import (
	"net/http"
	"testing"

	"nilswitt.dev/tmd-api/internal/testutil"
)

func TestUHSEndpoints(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)

	// svc-backup lacks uhs.manage but lists its scope's UHS.
	e.json(false, http.MethodPost, "/api/v1/uhs", `{"name":"Tent"}`, 403)
	e.json(false, http.MethodGet, "/api/v1/uhs?all=true", "", 403)

	tent := e.json(true, http.MethodPost, "/api/v1/uhs", `{"name":"Tent"}`, 201)

	id := testutil.As[string](t, tent["id"])
	if tent["active"] != true || tent["scope"] != nil || tent["function"] == nil || tent["patient_count"] != 0.0 {
		t.Fatalf("created %v", tent)
	}

	e.json(true, http.MethodPost, "/api/v1/uhs", `{"name":"tent"}`, 409)
	e.json(true, http.MethodPost, "/api/v1/uhs", `{"name":"Tent","scope":"`+missingID+`"}`, 422)
	e.json(true, http.MethodPost, "/api/v1/uhs", `{"name":"Old","active":false}`, 201)

	if n := len(testutil.As[[]any](t, e.json(false, http.MethodGet, "/api/v1/uhs?active=true", "", 200)["uhs"])); n != 1 {
		t.Errorf("%d active UHS", n)
	}

	e.json(true, http.MethodPatch, "/api/v1/uhs/"+id, `{"scope":"ignored","name":"Main"}`, 200)

	mission := testutil.As[string](t, e.json(false, http.MethodPost, "/api/v1/missions", `{"occurred_event":"Run"}`, 201)["id"])
	e.json(false, http.MethodPatch, "/api/v1/missions/"+mission, `{"status":"open"}`, 200)
	p := e.json(true, http.MethodPost, "/api/v1/patients", `{"missions":["`+mission+`"]}`, 201)

	pid := testutil.As[string](t, p["id"])
	if p["uhs"] != nil {
		t.Fatalf("uhs %v", p["uhs"])
	}

	e.json(true, http.MethodPut, "/api/v1/patients/"+pid+"/uhs", `{}`, 400)
	e.json(true, http.MethodPut, "/api/v1/patients/"+pid+"/uhs", `{"uhs":"`+missingID+`"}`, 422)

	assigned := e.json(true, http.MethodPut, "/api/v1/patients/"+pid+"/uhs", `{"uhs":"`+id+`"}`, 200)
	if u, _ := assigned["uhs"].(map[string]any); u[fieldName] != "Main" || u["in_scope"] != true || u["arrived_at"] != nil {
		t.Fatalf("assigned %v", assigned["uhs"])
	}

	e.json(true, http.MethodPost, "/api/v1/patients/"+missingID+"/uhs/arrival", "", 404)
	e.json(true, http.MethodPost, "/api/v1/patients/"+pid+"/uhs/checkout", "", 409)

	arrived := e.json(true, http.MethodPost, "/api/v1/patients/"+pid+"/uhs/arrival", "", 200)
	if u, _ := arrived["uhs"].(map[string]any); u["arrived_at"] == nil {
		t.Fatalf("arrived %v", arrived["uhs"])
	}

	if n := len(testutil.As[[]any](t, e.json(true, http.MethodGet, "/api/v1/patients?uhs="+id, "", 200)["patients"])); n != 1 {
		t.Errorf("%d patients in the UHS", n)
	}

	e.json(true, http.MethodDelete, "/api/v1/uhs/"+id, "", 409)

	walkIn := e.json(true, http.MethodPost, "/api/v1/patients", `{"uhs":"`+id+`"}`, 201)
	if ms := testutil.As[[]any](t, walkIn[entityMissions]); len(ms) != 0 || walkIn["uhs"] == nil || testutil.As[map[string]any](t, walkIn["uhs"])["arrived_at"] == nil {
		t.Fatalf("walk-in %v", walkIn)
	}

	e.json(true, http.MethodDelete, "/api/v1/patients/"+pid+"/uhs", `{"reason":"test"}`, 200)
	e.json(true, http.MethodDelete, "/api/v1/patients/"+pid+"/uhs", `{"reason":"test"}`, 404)

	stays := testutil.As[[]any](t, e.json(true, http.MethodGet, "/api/v1/patients/"+pid+"/uhs-history", "", 200)["stays"])
	if len(stays) != 1 || testutil.As[map[string]any](t, stays[0])["released_at"] == nil || testutil.As[map[string]any](t, stays[0])["arrived_by"] == nil {
		t.Fatalf("stays %v", stays)
	}

	walkInID := testutil.As[string](t, walkIn["id"])
	if out := e.json(true, http.MethodPost, "/api/v1/patients/"+walkInID+"/uhs/checkout", "", 200); out["uhs"] != nil {
		t.Fatalf("checked out %v", out["uhs"])
	}

	e.json(true, http.MethodPost, "/api/v1/patients/"+walkInID+"/uhs/checkout", "", 404)

	stays = testutil.As[[]any](t, e.json(true, http.MethodGet, "/api/v1/patients/"+walkInID+"/uhs-history", "", 200)["stays"])
	if s := testutil.As[map[string]any](t, stays[0]); s["checked_out_by"] == nil || s["release_reason"] != nil {
		t.Fatalf("checked-out stays %v", stays)
	}

	e.json(true, http.MethodDelete, "/api/v1/uhs/"+id, "", 204)
	e.json(true, http.MethodGet, "/api/v1/uhs/"+id, "", 404)
}

func TestTransportEndpoints(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)

	group := testutil.As[string](t, e.json(true, http.MethodPost, "/api/v1/mission-type-groups", `{"name":"Transport"}`, 201)["id"])

	mtype := e.json(true, http.MethodPost, "/api/v1/mission-types",
		`{"name":"Ambulance","group_id":"`+group+`","transport_request":true}`, 201)
	if mtype["transport_request"] != true {
		t.Fatalf("type %v", mtype)
	}

	typeID := testutil.As[string](t, mtype["id"])
	if v := e.json(true, http.MethodPatch, "/api/v1/mission-types/"+typeID, `{"description":"x"}`, 200); v["transport_request"] != true {
		t.Errorf("patched type %v", v)
	}

	tent := e.json(true, http.MethodPost, "/api/v1/uhs",
		`{"name":"Tent","address_city":"Bonn","address_coordinates":{"lat":50.7,"lon":7.1}}`, 201)
	if tent["address_city"] != "Bonn" || tent["address_street"] != "" || tent["address_coordinates"] == nil {
		t.Fatalf("UHS %v", tent)
	}

	id := testutil.As[string](t, tent["id"])
	if v := e.json(true, http.MethodPatch, "/api/v1/uhs/"+id, `{"address_street":"Main St"}`, 200); v["address_street"] != "Main St" || v["address_city"] != "Bonn" {
		t.Errorf("patched UHS %v", v)
	}

	e.json(true, http.MethodPatch, "/api/v1/uhs/"+id, `{"address_coordinates":{"lat":91,"lon":0}}`, 400)

	// The UHS session's part is covered by the repository tests: the test
	// router keeps user functions in memory, without the UHS ones.
	p := testutil.As[string](t, e.json(true, http.MethodPost, "/api/v1/patients", `{"uhs":"`+id+`"}`, 201)["id"])
	path := "/api/v1/patients/" + p + "/transport"
	e.json(true, http.MethodGet, path, "", 404)
	e.json(true, http.MethodPost, path, `{}`, 400)
	e.json(true, http.MethodPost, path, `{"mission_type":"`+typeID+`"}`, 403)
	e.json(true, http.MethodGet, "/api/v1/patients/"+missingID+"/transport", "", 404)

	if got := testutil.As[[]any](t, e.json(true, http.MethodGet, path+"s", "", 200)["transports"]); len(got) != 0 {
		t.Errorf("transports %v", got)
	}

	e.json(true, http.MethodGet, "/api/v1/patients/"+missingID+"/transports", "", 404)

	mission := testutil.As[string](t, e.json(true, http.MethodPost, "/api/v1/missions", `{"occurred_event":"Run"}`, 201)["id"])
	dst := "/api/v1/missions/" + mission + "/destination"
	e.json(true, http.MethodPatch, dst, `{"address_city":"X"}`, 400)
	e.json(true, http.MethodPatch, dst, `{"destination_city":"X"}`, 404)
}
