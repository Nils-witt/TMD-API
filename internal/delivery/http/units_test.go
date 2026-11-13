package http_test

import (
	"encoding/json"
	"testing"
	"time"

	httpdelivery "github.com/nils-witt/universal-go-api/internal/delivery/http"
	"github.com/nils-witt/universal-go-api/internal/domain"
)

type fakeUnits struct{}

func (fakeUnits) Units() []domain.Unit {
	at := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	return []domain.Unit{{ID: "u1", Name: "RTW 1", CallSign: "RK 1", Function: "83", Status: &domain.UnitStatus{Code: 3, At: at}, UpdatedAt: at}}
}

func (fakeUnits) StatusChanges(limit int) []domain.UnitStatusChange {
	at := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	from, to := 2, 3
	out := []domain.UnitStatusChange{
		{UnitID: "u1", Name: "RTW 1", CallSign: "RK 1", From: &from, To: &to, At: at, ReceivedAt: at},
		{UnitID: "u1", Name: "RTW 1", CallSign: "RK 1", To: &from, At: at.Add(-time.Hour), ReceivedAt: at},
	}
	return out[:min(limit, len(out))]
}

func (fakeUnits) Connected() bool { return true }

func (f fakeUnits) Unit(id string) (domain.Unit, bool) {
	// Assignable, but not listed, so the listing tests see one unit.
	if id == "u2" {
		return domain.Unit{ID: "u2", Name: "RTW 2", CallSign: "RK 2"}, true
	}
	for _, u := range f.Units() {
		if u.ID == id {
			return u, true
		}
	}
	return domain.Unit{}, false
}

func TestUnits_Disabled(t *testing.T) {
	t.Parallel()
	env := newEnv(t)
	if rec := getAs(env, "/api/v1/units"); rec.Code != 200 || rec.Body.String() != `{"enabled":false,"connected":false,"units":[]}` {
		t.Errorf("units = %d %s", rec.Code, rec.Body)
	}
	if rec := getAs(env, "/api/v1/units/status-changes"); rec.Code != 200 || rec.Body.String() != `{"enabled":false,"connected":false,"changes":[]}` {
		t.Errorf("changes = %d %s", rec.Code, rec.Body)
	}
}

func TestUnits(t *testing.T) {
	t.Parallel()
	env := newEnvWithAdminGroup(t, adminGroup, func(d *httpdelivery.Deps) { d.Units = fakeUnits{} })
	rec := getAs(env, "/api/v1/units")
	if want := `{"enabled":true,"connected":true,"units":[{"id":"u1","name":"RTW 1","call_sign":"RK 1","function":"83","status":{"code":3,"at":"2026-11-13T12:00:00.000Z"},"updated_at":"2026-11-13T12:00:00.000Z"}]}`; rec.Code != 200 || rec.Body.String() != want {
		t.Errorf("units = %d %s", rec.Code, rec.Body)
	}

	rec = getAs(env, "/api/v1/units/status-changes?limit=1")
	var v struct {
		Changes []map[string]any `json:"changes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil || rec.Code != 200 || len(v.Changes) != 1 ||
		v.Changes[0]["from"] != 2.0 || v.Changes[0]["to"] != 3.0 || v.Changes[0]["call_sign"] != "RK 1" {
		t.Errorf("changes = %d %s", rec.Code, rec.Body)
	}
	for _, limit := range []string{"0", "501", "x"} {
		if rec := getAs(env, "/api/v1/units/status-changes?limit="+limit); rec.Code != 400 {
			t.Errorf("limit %s: %d", limit, rec.Code)
		}
	}
}
