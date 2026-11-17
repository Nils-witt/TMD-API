package http_test

import (
	"net/http"
	"testing"
)

func TestUHSEndpoints(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)

	// svc-backup lacks uhs.manage but lists its scope's UHS.
	e.json(false, http.MethodPost, "/api/v1/uhs", `{"name":"Tent"}`, 403)
	e.json(false, http.MethodGet, "/api/v1/uhs?all=true", "", 403)

	tent := e.json(true, http.MethodPost, "/api/v1/uhs", `{"name":"Tent"}`, 201)
	id := tent["id"].(string)
	if tent["active"] != true || tent["scope"] != nil || tent["function"] == nil || tent["patient_count"] != 0.0 {
		t.Fatalf("created %v", tent)
	}
	e.json(true, http.MethodPost, "/api/v1/uhs", `{"name":"tent"}`, 409)
	e.json(true, http.MethodPost, "/api/v1/uhs", `{"name":"Tent","scope":"`+missingID+`"}`, 422)
	e.json(true, http.MethodPost, "/api/v1/uhs", `{"name":"Old","active":false}`, 201)
	if n := len(e.json(false, http.MethodGet, "/api/v1/uhs?active=true", "", 200)["uhs"].([]any)); n != 1 {
		t.Errorf("%d active UHS", n)
	}
	e.json(true, http.MethodPatch, "/api/v1/uhs/"+id, `{"scope":"ignored","name":"Main"}`, 200)

	mission := e.json(false, http.MethodPost, "/api/v1/missions", `{"occurred_event":"Run"}`, 201)["id"].(string)
	e.json(false, http.MethodPatch, "/api/v1/missions/"+mission, `{"status":"open"}`, 200)
	p := e.json(true, http.MethodPost, "/api/v1/patients", `{"missions":["`+mission+`"]}`, 201)
	pid := p["id"].(string)
	if p["uhs"] != nil {
		t.Fatalf("uhs %v", p["uhs"])
	}
	e.json(true, http.MethodPut, "/api/v1/patients/"+pid+"/uhs", `{}`, 400)
	e.json(true, http.MethodPut, "/api/v1/patients/"+pid+"/uhs", `{"uhs":"`+missingID+`"}`, 422)
	assigned := e.json(true, http.MethodPut, "/api/v1/patients/"+pid+"/uhs", `{"uhs":"`+id+`"}`, 200)
	if u, _ := assigned["uhs"].(map[string]any); u["name"] != "Main" || u["in_scope"] != true || u["arrived_at"] != nil {
		t.Fatalf("assigned %v", assigned["uhs"])
	}
	e.json(true, http.MethodPost, "/api/v1/patients/"+missingID+"/uhs/arrival", "", 404)
	e.json(true, http.MethodPost, "/api/v1/patients/"+pid+"/uhs/checkout", "", 409)
	arrived := e.json(true, http.MethodPost, "/api/v1/patients/"+pid+"/uhs/arrival", "", 200)
	if u, _ := arrived["uhs"].(map[string]any); u["arrived_at"] == nil {
		t.Fatalf("arrived %v", arrived["uhs"])
	}
	if n := len(e.json(true, http.MethodGet, "/api/v1/patients?uhs="+id, "", 200)["patients"].([]any)); n != 1 {
		t.Errorf("%d patients in the UHS", n)
	}
	e.json(true, http.MethodDelete, "/api/v1/uhs/"+id, "", 409)
	walkIn := e.json(true, http.MethodPost, "/api/v1/patients", `{"uhs":"`+id+`"}`, 201)
	if ms := walkIn["missions"].([]any); len(ms) != 0 || walkIn["uhs"] == nil || walkIn["uhs"].(map[string]any)["arrived_at"] == nil {
		t.Fatalf("walk-in %v", walkIn)
	}

	e.json(true, http.MethodDelete, "/api/v1/patients/"+pid+"/uhs", `{"reason":"test"}`, 200)
	e.json(true, http.MethodDelete, "/api/v1/patients/"+pid+"/uhs", `{"reason":"test"}`, 404)
	stays := e.json(true, http.MethodGet, "/api/v1/patients/"+pid+"/uhs-history", "", 200)["stays"].([]any)
	if len(stays) != 1 || stays[0].(map[string]any)["released_at"] == nil || stays[0].(map[string]any)["arrived_by"] == nil {
		t.Fatalf("stays %v", stays)
	}
	walkInID := walkIn["id"].(string)
	if out := e.json(true, http.MethodPost, "/api/v1/patients/"+walkInID+"/uhs/checkout", "", 200); out["uhs"] != nil {
		t.Fatalf("checked out %v", out["uhs"])
	}
	e.json(true, http.MethodPost, "/api/v1/patients/"+walkInID+"/uhs/checkout", "", 404)
	stays = e.json(true, http.MethodGet, "/api/v1/patients/"+walkInID+"/uhs-history", "", 200)["stays"].([]any)
	if s := stays[0].(map[string]any); s["checked_out_by"] == nil || s["release_reason"] != nil {
		t.Fatalf("checked-out stays %v", stays)
	}
	e.json(true, http.MethodDelete, "/api/v1/uhs/"+id, "", 204)
	e.json(true, http.MethodGet, "/api/v1/uhs/"+id, "", 404)
}
