package http_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	httpdelivery "nilswitt.dev/tmd-api/internal/delivery/http"
	"nilswitt.dev/tmd-api/internal/domain"
)

type fakeUnits struct{}

func (fakeUnits) Units() []domain.Unit {
	at := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	acked := at.Add(time.Minute)

	return []domain.Unit{{
		ID: "u1", Name: unitRTW1, CallSign: unitRK1, Function: "83", Status: &domain.UnitStatus{Code: 3, At: at},
		Requests:  []domain.UnitStatusRequest{{Code: 0, At: at}, {Code: 5, At: at, AcknowledgedAt: &acked, AcknowledgedBy: "universam"}},
		Position:  &domain.UnitPosition{Lat: 50.7, Lon: 7.1, Accuracy: new(25.0), At: &at},
		Symbol:    map[string]string{"grundzeichen": "fahrzeug"},
		UpdatedAt: at,
	}}
}

// Acknowledge knows u1's 0 and 5 only.
func (fakeUnits) Acknowledge(_ context.Context, id string, code int) error {
	switch {
	case id == "u1" && (code == 0 || code == 5):
		return nil
	case id == "down":
		return errors.New("units server down")
	default:
		return fmt.Errorf("%w: no such request", domain.ErrNotFound)
	}
}

func postAs(env testEnv, target string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, target, nil)
	req.Header.Set(proxyHeader, "CN=svc-backup,O=Example")
	req.Header.Set(sessionHeader, svcSession(env))

	rec := httptest.NewRecorder()
	env.router.ServeHTTP(rec, req)

	return rec
}

func (fakeUnits) StatusChanges(limit int) []domain.UnitStatusChange {
	at := time.Date(2026, 11, 13, 12, 0, 0, 0, time.UTC)
	from, to := 2, 3
	out := []domain.UnitStatusChange{
		{UnitID: "u1", Name: unitRTW1, CallSign: unitRK1, From: &from, To: &to, At: at, ReceivedAt: at, Request: true},
		{UnitID: "u1", Name: unitRTW1, CallSign: unitRK1, To: &from, At: at.Add(-time.Hour), ReceivedAt: at},
	}

	return out[:min(limit, len(out))]
}

func (fakeUnits) Connected() bool { return true }

// PositionsAt knows u1's position, and fails for times before 2026.
func (fakeUnits) PositionsAt(_ context.Context, at time.Time) ([]domain.UnitPositionAt, error) {
	if at.Year() < 2026 {
		return nil, errors.New("units server down")
	}

	measured := at.Add(-time.Minute)

	return []domain.UnitPositionAt{{UnitID: "u1", Lat: 50.6, Lon: 7, At: &measured}}, nil
}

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
	if want := `{"enabled":true,"connected":true,"units":[{"id":"u1","name":"RTW 1","call_sign":"RK 1","function":"83","tactical_name":null,"symbol":{"grundzeichen":"fahrzeug"},"status":{"code":3,"at":"2026-11-13T12:00:00.000Z"},"requests":[{"code":0,"at":"2026-11-13T12:00:00.000Z","acknowledged_at":null,"acknowledged_by":null},{"code":5,"at":"2026-11-13T12:00:00.000Z","acknowledged_at":"2026-11-13T12:01:00.000Z","acknowledged_by":"universam"}],"position":{"lat":50.7,"lon":7.1,"accuracy":25,"course":null,"at":"2026-11-13T12:00:00.000Z"},"updated_at":"2026-11-13T12:00:00.000Z"}]}`; rec.Code != 200 || rec.Body.String() != want {
		t.Errorf("units = %d %s", rec.Code, rec.Body)
	}

	if rec := getAs(env, "/api/v1/units?all=true"); rec.Code != 200 || !strings.Contains(rec.Body.String(), `"id":"u1"`) {
		t.Errorf("all = %d %s", rec.Code, rec.Body)
	}

	if rec := getAs(env, "/api/v1/units?all=x"); rec.Code != 400 {
		t.Errorf("all=x: %d %s", rec.Code, rec.Body)
	}

	rec = getAs(env, "/api/v1/units/status-changes?limit=1")

	var v struct {
		Changes []map[string]any `json:"changes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil || rec.Code != 200 || len(v.Changes) != 1 ||
		v.Changes[0]["from"] != 2.0 || v.Changes[0]["to"] != 3.0 || v.Changes[0]["call_sign"] != unitRK1 || v.Changes[0]["request"] != true {
		t.Errorf("changes = %d %s", rec.Code, rec.Body)
	}

	for _, limit := range []string{"0", "501", "x"} {
		if rec := getAs(env, "/api/v1/units/status-changes?limit="+limit); rec.Code != 400 {
			t.Errorf("limit %s: %d", limit, rec.Code)
		}
	}
}

func TestUnits_Positions(t *testing.T) {
	t.Parallel()

	if rec := getAs(newEnv(t), "/api/v1/units/positions?at=2026-11-13T12:00:00Z"); rec.Code != 200 || rec.Body.String() != `{"enabled":false,"connected":false,"positions":[]}` {
		t.Errorf("disabled = %d %s", rec.Code, rec.Body)
	}

	env := newEnvWithAdminGroup(t, adminGroup, func(d *httpdelivery.Deps) { d.Units = fakeUnits{} })

	want := `{"enabled":true,"connected":true,"positions":[{"unit_id":"u1","lat":50.6,"lon":7,"accuracy":null,"course":null,"at":"2026-11-13T11:59:00.000Z"}]}`
	if rec := getAs(env, "/api/v1/units/positions?at=2026-11-13T13:00:00%2B01:00"); rec.Code != 200 || rec.Body.String() != want {
		t.Errorf("positions = %d %s", rec.Code, rec.Body)
	}

	for query, code := range map[string]int{"": 400, "?at=yesterday": 400, "?at=2025-01-01T00:00:00Z": 502} {
		if rec := getAs(env, "/api/v1/units/positions"+query); rec.Code != code {
			t.Errorf("%q: %d %s, want %d", query, rec.Code, rec.Body, code)
		}
	}
}

func TestUnits_Acknowledge(t *testing.T) {
	t.Parallel()

	if rec := postAs(newEnv(t), "/api/v1/units/u1/requests/5/acknowledge"); rec.Code != 503 {
		t.Errorf("disabled: %d %s", rec.Code, rec.Body)
	}

	env := newEnvWithAdminGroup(t, adminGroup, func(d *httpdelivery.Deps) { d.Units = fakeUnits{} })
	for path, want := range map[string]int{
		"/api/v1/units/u1/requests/5/acknowledge":   204,
		"/api/v1/units/u1/requests/9/acknowledge":   404,
		"/api/v1/units/u1/requests/x/acknowledge":   404,
		"/api/v1/units/down/requests/5/acknowledge": 502,
	} {
		if rec := postAs(env, path); rec.Code != want {
			t.Errorf("%s: %d %s, want %d", path, rec.Code, rec.Body, want)
		}
	}
}
