package http_test

import (
	"context"
	"net/http"
	"testing"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/testutil"
)

// alarmingUnits are fakeUnits that accept every notification.
type alarmingUnits struct{ fakeUnits }

func (alarmingUnits) SendNotification(_ context.Context, n domain.UnitNotification) (domain.UnitNotification, error) {
	return n, nil
}

func TestAaoEndpoints(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)

	// The catalogs are readable by everyone, changeable with aao.manage.
	wantDetail(t, e.json(false, http.MethodPost, "/api/v1/unit-types", `{"name":"RTW","function_code":"83"}`, 403), "needs permission")
	wantDetail(t, e.json(true, http.MethodPost, "/api/v1/unit-types", `{"name":"RTW"}`, 400), "function_code is required")
	rtw := testutil.As[string](t, e.json(true, http.MethodPost, "/api/v1/unit-types", `{"name":"RTW","function_code":"83"}`, 201)["id"])
	ktw := testutil.As[string](t, e.json(true, http.MethodPost, "/api/v1/unit-types", `{"name":"KTW","function_code":"85"}`, 201)["id"])
	e.json(true, http.MethodPost, "/api/v1/unit-types", `{"name":"rtw","function_code":"84"}`, 409)

	if units := testutil.As[[]any](t, e.json(false, http.MethodGet, "/api/v1/unit-types/"+rtw+"/units", "", 200)["units"]); len(units) != 1 {
		t.Errorf("units of RTW = %v, want u1", units)
	}

	group := testutil.As[string](t, e.json(true, http.MethodPost, "/api/v1/mission-type-groups", `{"name":"Rescue"}`, 201)["id"])
	mtype := testutil.As[string](t, e.json(true, http.MethodPost, "/api/v1/mission-types", `{"name":"RD 1","group_id":"`+group+`"}`, 201)["id"])

	body := `{"mission_type_id":"` + mtype + `","max_distance_m":50000,"items":[{"unit_type_id":"` + rtw + `","count":2}]}`
	wantDetail(t, e.json(false, http.MethodPost, "/api/v1/aao-rules", body, 403), "needs permission")
	rule := e.json(true, http.MethodPost, "/api/v1/aao-rules", body, 201)
	ruleID := testutil.As[string](t, rule["id"])
	items := testutil.As[[]any](t, rule["items"])
	itemID := testutil.As[string](t, testutil.As[map[string]any](t, items[0])["id"])

	e.json(true, http.MethodPost, "/api/v1/aao-rules", body, 409)

	sub := e.json(true, http.MethodPost, "/api/v1/aao-substitutions", `{"rule_id":"`+ruleID+`","unit_type_id":"`+rtw+`","substitute_id":"`+ktw+`","priority":1}`, 201)
	if sub["rule_id"] != ruleID {
		t.Errorf("substitution %v", sub)
	}

	e.json(true, http.MethodPost, "/api/v1/aao-substitutions", `{"unit_type_id":"`+ktw+`","substitute_id":"`+rtw+`"}`, 201)
	e.json(true, http.MethodPost, "/api/v1/aao-substitutions", `{"unit_type_id":"`+rtw+`","substitute_id":"`+rtw+`"}`, 400)

	if subs := testutil.As[[]any](t, e.json(false, http.MethodGet, "/api/v1/aao-substitutions?rule=global", "", 200)["aao_substitutions"]); len(subs) != 1 {
		t.Errorf("global substitutions = %v", subs)
	}

	e.json(false, http.MethodGet, "/api/v1/aao-substitutions?rule=nope", "", 400)

	// The settings: the defaults, then u1's status 3 becomes proposable.
	if s := e.json(false, http.MethodGet, "/api/v1/aao-settings", "", 200); len(testutil.As[[]any](t, s["proposable_statuses"])) != 2 {
		t.Errorf("default settings %v", s)
	}

	e.json(true, http.MethodPut, "/api/v1/aao-settings", `{"proposable_statuses":[5]}`, 400)
	e.json(false, http.MethodPut, "/api/v1/aao-settings", `{"proposable_statuses":[3]}`, 403)
	e.json(true, http.MethodPut, "/api/v1/aao-settings", `{"proposable_statuses":[3]}`, 200)

	// An open mission near u1 gets it proposed, one RTW short; a draft is
	// not dispatched yet.
	mission := testutil.As[string](t, e.json(false, http.MethodPost, "/api/v1/missions",
		`{"occurred_event":"Fall","mission_type":"`+mtype+`","address_coordinates":{"lat":50.71,"lon":7.1}}`, 201)["id"])
	if p := e.json(false, http.MethodGet, "/api/v1/missions/"+mission+"/aao-proposal", "", 200); p["status"] != "not_dispatchable" {
		t.Errorf("draft's proposal %v", p)
	}

	e.json(false, http.MethodPatch, "/api/v1/missions/"+mission, `{"status":"open"}`, 200)
	p := e.json(false, http.MethodGet, "/api/v1/missions/"+mission+"/aao-proposal", "", 200)

	if p["status"] != "ok" || p["rule_id"] != ruleID {
		t.Fatalf("proposal %v", p)
	}

	item := testutil.As[map[string]any](t, testutil.As[[]any](t, p["items"])[0])
	proposed := testutil.As[[]any](t, item["proposed"])

	if item["item_id"] != itemID || item["missing"] != float64(1) || len(proposed) != 1 {
		t.Fatalf("item %v", item)
	}

	if u := testutil.As[map[string]any](t, proposed[0]); u["unit_id"] != "u1" || u["status"] != float64(3) || u["accuracy_m"] != float64(25) ||
		u["substitute_for"] != nil {
		t.Errorf("proposed %v", u)
	}

	cands := e.json(false, http.MethodGet, "/api/v1/missions/"+mission+"/aao-proposal/candidates?item="+itemID, "", 200)
	if cands["status"] != "ok" || len(testutil.As[[]any](t, cands["units"])) != 0 {
		t.Errorf("candidates %v", cands)
	}

	e.json(false, http.MethodGet, "/api/v1/missions/"+mission+"/aao-proposal/candidates?item="+itemID+"&offset=-1", "", 400)

	// The operator may assign, but not alarm; u1 is then taken.
	res := e.json(false, http.MethodPost, "/api/v1/missions/"+mission+"/aao-assign",
		`{"units":[{"unit_id":"u1","substitute_for":null},{"unit_id":"nope"}],"alarm":true}`, 200)
	results := testutil.As[[]any](t, res["results"])
	first, second := testutil.As[map[string]any](t, results[0]), testutil.As[map[string]any](t, results[1])

	if first["outcome"] != "assigned_alarm_not_permitted" || first["error"] != nil {
		t.Errorf("u1: %v", first)
	}

	if mu := testutil.As[map[string]any](t, first["mission_unit"]); mu["aao_assigned"] != true || mu["aao_substitutes"] != nil {
		t.Errorf("u1's assignment %v", mu)
	}

	if second["outcome"] != "failed" || second["mission_unit"] != nil || second["error"] == nil {
		t.Errorf("nope: %v", second)
	}

	e.json(false, http.MethodPost, "/api/v1/missions/"+mission+"/aao-assign", `{"units":[]}`, 400)

	// With units.alarm, u2 (assignable, of no type) is assigned and alarmed.
	res = e.json(true, http.MethodPost, "/api/v1/missions/"+mission+"/aao-assign",
		`{"units":[{"unit_id":"u2","substitute_for":"`+rtw+`"}],"alarm":true}`, 200)
	if r := testutil.As[map[string]any](t, testutil.As[[]any](t, res["results"])[0]); r["outcome"] != "assigned" {
		t.Errorf("u2: %v", r)
	}

	// u1's assignment is alarmed again with units.alarm only.
	assignment := testutil.As[string](t, testutil.As[map[string]any](t, first["mission_unit"])["id"])
	wantDetail(t, e.json(false, http.MethodPost, "/api/v1/mission-units/"+assignment+"/alarm", "", 403), "needs permission")
	e.json(true, http.MethodPost, "/api/v1/mission-units/"+assignment+"/alarm", "", 204)
	e.json(true, http.MethodPost, "/api/v1/mission-units/00000000-0000-7000-8000-0000000000ff/alarm", "", 404)

	// So are updates and aborts of its mission.
	notify := "/api/v1/mission-units/" + assignment + "/notify"
	wantDetail(t, e.json(false, http.MethodPost, notify, `{"kind":"mission_abort"}`, 403), "needs permission")
	e.json(true, http.MethodPost, notify, `{"kind":"mission_abort","reason":"False alarm"}`, 204)
	e.json(true, http.MethodPost, notify, `{"kind":"mission_update","changed":["address"]}`, 204)
	wantDetail(t, e.json(true, http.MethodPost, notify, `{"kind":"mission_update"}`, 400), "must name what changed")
	wantDetail(t, e.json(true, http.MethodPost, notify, `{"kind":"alarm"}`, 400), "kind must be")
	wantDetail(t, e.json(true, http.MethodPost, notify, `{}`, 400), "kind is required")

	p = e.json(false, http.MethodGet, "/api/v1/missions/"+mission+"/aao-proposal", "", 200)
	if item := testutil.As[map[string]any](t, testutil.As[[]any](t, p["items"])[0]); item["assigned"] != float64(2) || item["missing"] != float64(0) {
		t.Errorf("after assigning: %v", item)
	}

	// Deleting the mission type deletes its rule.
	e.json(true, http.MethodDelete, "/api/v1/mission-types/"+mtype, "", 204)
	e.json(false, http.MethodGet, "/api/v1/aao-rules/"+ruleID, "", 404)
}
