package unitserver_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/infrastructure/unitserver"
)

const token = "secret-token"

// The unit the fake units server knows.
const testUnitID = "01900000-0000-7000-8000-000000000001"

const unitJSON = `{"id":"01900000-0000-7000-8000-000000000001","name":"RTW 1","status":{"code":3,"timestamp":"2026-11-13T12:00:00Z"},
	"tacticalName":{"organisation":"Rotkreuz","regionalAssociation":"Musterstadt","localAssociation":"12","function":"83","number":"1"},
	"requests":[{"code":5,"timestamp":"2026-11-13T12:00:02Z","acknowledgedAt":null,"acknowledgedBy":null},
		{"code":9,"timestamp":"2026-11-13T12:00:03Z","acknowledgedAt":"2026-11-13T12:01:00Z","acknowledgedBy":"universam"}],
	"updatedAt":"2026-11-13T12:00:01Z","symbol":{"grundzeichen":"fahrzeug","organisation":""},
	"position":{"lat":50.7,"lon":7.1,"height":null,"accuracy":5,"speed":null,"course":null,"timestamp":"2026-11-13T12:00:00Z"}}`

func newServer(t *testing.T) *httptest.Server {
	t.Helper()

	mux := http.NewServeMux()
	authed := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer "+token {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}

			h(w, r)
		}
	}
	mux.HandleFunc("GET /api/units", authed(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[` + unitJSON + `,{"id":"01900000-0000-7000-8000-000000000002","name":"Old","updatedAt":"2026-11-13T11:00:00Z"}]`))
	}))
	mux.HandleFunc("POST /api/units/{id}/status-requests/{code}/acknowledge", authed(func(w http.ResponseWriter, r *http.Request) {
		switch r.PathValue("id") + "/" + r.PathValue("code") {
		case "01900000-0000-7000-8000-000000000001/5":
			_, _ = w.Write([]byte(unitJSON))
		case "01900000-0000-7000-8000-000000000003/5":
			w.WriteHeader(http.StatusAccepted)
		case "01900000-0000-7000-8000-000000000001/9":
			http.Error(w, `{"error":"the unit has no status request of this code"}`, http.StatusNotFound)
		default:
			http.Error(w, "boom", http.StatusInternalServerError)
		}
	}))
	mux.HandleFunc("POST /api/units/{id}/notifications", authed(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if r.PathValue("id") != testUnitID || json.NewDecoder(r.Body).Decode(&body) != nil {
			http.Error(w, `{"error":"unit not found"}`, http.StatusNotFound)
			return
		}

		if body["kind"] != "alarm" || body["title"] != "Fire" || body["referenceId"] != "m1" || body["lat"] != 50.7 || body["address"] != nil {
			http.Error(w, "unexpected body", http.StatusBadRequest)
			return
		}

		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"id":"a1","kind":"alarm","unitId":"01900000-0000-7000-8000-000000000001","lat":50.7,"lon":7.1,"title":"Fire","address":null,` +
			`"details":"Floor 3","referenceId":"m1","timestamp":"2026-11-13T12:00:00Z"}`))
	}))
	mux.HandleFunc("GET /api/units/positions", authed(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("at") != "2026-11-13T11:00:00Z" {
			http.Error(w, `{"error":"unexpected at"}`, http.StatusBadRequest)
			return
		}

		_, _ = w.Write([]byte(`[{"unitId":"01900000-0000-7000-8000-000000000001","lat":50.6,"lon":7,"height":null,` +
			`"accuracy":null,"speed":null,"course":90,"timestamp":"2026-11-13T10:59:00Z","recordedAt":"2026-11-13T10:59:01Z"}]`))
	}))
	mux.HandleFunc("GET /api/units/events", authed(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow() }()

		ctx := r.Context()
		for _, msg := range []string{
			`not json`,
			`{"type":"renamed","id":"01900000-0000-7000-8000-000000000001"}`,
			`{"type":"updated","id":"01900000-0000-7000-8000-000000000001","unit":` + unitJSON + `}`,
			`{"type":"deleted","id":"01900000-0000-7000-8000-000000000002"}`,
		} {
			if err := conn.Write(ctx, websocket.MessageText, []byte(msg)); err != nil {
				return
			}
		}

		_ = conn.Close(websocket.StatusNormalClosure, "")
	}))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)

	return srv
}

func TestClient(t *testing.T) {
	t.Parallel()
	srv := newServer(t)

	c, err := unitserver.New(srv.URL+"/", token)
	if err != nil {
		t.Fatal(err)
	}

	units, err := c.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	if len(units) != 2 {
		t.Fatalf("units = %+v", units)
	}

	u := units[0]
	if u.CallSign != "Rotkreuz Musterstadt 12/83-1" || u.Function != "83" || u.Status == nil || u.Status.Code != 3 {
		t.Errorf("unit = %+v", u)
	}

	if n := u.TacticalName; n == nil || n.Organisation != "Rotkreuz" || n.Number != "1" || len(u.Symbol) != 1 || u.Symbol["grundzeichen"] != "fahrzeug" {
		t.Errorf("tactical name = %+v, symbol = %v", u.TacticalName, u.Symbol)
	}

	if p := u.Position; p == nil || p.Lat != 50.7 || p.Lon != 7.1 || p.Accuracy == nil || *p.Accuracy != 5 || p.Course != nil || p.At == nil {
		t.Errorf("position = %+v", u.Position)
	}

	if units[1].Status != nil || units[1].CallSign != "" || units[1].Function != "" || units[1].Requests != nil || units[1].Position != nil || units[1].TacticalName != nil || units[1].Symbol != nil {
		t.Errorf("unit without status = %+v", units[1])
	}

	if r := u.Requests; len(r) != 2 || r[0].Code != 5 || !r[0].Pending() || r[1].Pending() || r[1].AcknowledgedBy != "universam" {
		t.Errorf("requests = %+v", r)
	}

	for _, id := range []string{testUnitID, "01900000-0000-7000-8000-000000000003"} {
		if err := c.Acknowledge(t.Context(), id, 5); err != nil {
			t.Errorf("acknowledge %s: %v", id, err)
		}
	}

	if err := c.Acknowledge(t.Context(), testUnitID, 9); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("acknowledge without request: %v, want ErrNotFound", err)
	}
	// The units server's unit IDs are UUIDs, sent in canonical form.
	if err := c.Acknowledge(t.Context(), strings.ToUpper(testUnitID), 5); err != nil {
		t.Errorf("acknowledge with an upper-case id: %v", err)
	}
	// Anything else must not reach other upstream paths.
	for _, id := range []string{"", ".", "..", "u1", "../../admin", "01900000-0000-7000-8000-000000000001/../01900000-0000-7000-8000-000000000002", `a\b`} {
		if err := c.Acknowledge(t.Context(), id, 5); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("acknowledge %q: %v, want ErrNotFound", id, err)
		}
	}

	var statusErr *unitserver.StatusError
	if err := c.Acknowledge(t.Context(), testUnitID, 0); !errors.As(err, &statusErr) || statusErr.Status != 500 || errors.Is(err, domain.ErrNotFound) {
		t.Errorf("failed acknowledgement: %v", err)
	}

	// Sent in UTC, whatever zone it was asked in.
	at := time.Date(2026, 11, 13, 12, 0, 0, 0, time.FixedZone("CET", 3600))

	positions, err := c.PositionsAt(t.Context(), at)
	if err != nil || len(positions) != 1 || positions[0].UnitID != testUnitID ||
		positions[0].Lat != 50.6 || positions[0].Course == nil || *positions[0].Course != 90 || positions[0].At == nil {
		t.Errorf("positions = %+v, %v", positions, err)
	}

	if _, err := c.PositionsAt(t.Context(), at.Add(time.Hour)); !errors.As(err, new(*unitserver.StatusError)) {
		t.Errorf("positions refused: %v, want a StatusError", err)
	}

	alarm := domain.UnitNotification{
		Kind: domain.UnitNotificationAlarm, UnitID: testUnitID, Coordinates: &domain.Coordinates{Lat: 50.7, Lon: 7.1},
		Title: "Fire", Details: "Floor 3", ReferenceID: "m1",
	}

	got, err := c.SendNotification(t.Context(), alarm)
	if err != nil || got.ID != "a1" || got.Details != "Floor 3" || got.Address != "" || got.ReferenceID != "m1" ||
		got.Kind != domain.UnitNotificationAlarm || got.Coordinates == nil || got.Coordinates.Lat != 50.7 {
		t.Errorf("alarm = %+v, %v", got, err)
	}

	for _, id := range []string{"01900000-0000-7000-8000-000000000002", "../../admin"} {
		alarm.UnitID = id
		if _, err := c.SendNotification(t.Context(), alarm); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("alarm %q: %v, want ErrNotFound", id, err)
		}
	}

	stream, err := c.Subscribe(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stream.Close() }()

	ev, err := stream.Next(t.Context())
	if err != nil || ev.Type != domain.UnitUpdated || ev.Unit == nil || ev.Unit.Status.Code != 3 {
		t.Fatalf("first event = %+v, %v; want the update, skipping what is not understood", ev, err)
	}

	ev, err = stream.Next(t.Context())
	if err != nil || ev.Type != domain.UnitDeleted || ev.ID != "01900000-0000-7000-8000-000000000002" {
		t.Fatalf("second event = %+v, %v", ev, err)
	}

	if _, err := stream.Next(t.Context()); err == nil {
		t.Error("closed stream: no error")
	}
}

func TestClient_Unauthorized(t *testing.T) {
	t.Parallel()
	srv := newServer(t)

	c, err := unitserver.New(srv.URL, "wrong")
	if err != nil {
		t.Fatal(err)
	}

	var se *unitserver.StatusError
	if _, err := c.List(t.Context()); !errors.As(err, &se) || se.Status != 401 {
		t.Errorf("list: %v, want 401", err)
	}

	if _, err := c.Subscribe(context.Background()); !errors.As(err, &se) || se.Status != 401 {
		t.Errorf("subscribe: %v, want 401", err)
	}
}

func TestNew(t *testing.T) {
	t.Parallel()

	for _, url := range []string{"ftp://localhost", "https://", "http://"} {
		if _, err := unitserver.New(url, token); err == nil {
			t.Errorf("%s accepted", url)
		}
	}

	if _, err := unitserver.New("https://units.example.org", ""); err == nil {
		t.Error("empty token accepted")
	}

	for _, url := range []string{"http://127.0.0.1:8081", "http://units:8080"} {
		if _, err := unitserver.New(url, token); err != nil {
			t.Errorf("%s: %v", url, err)
		}
	}
}

// newHoldingServer serves an event stream that stays open without events.
func newHoldingServer(t *testing.T) *httptest.Server {
	t.Helper()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer func() { _ = conn.CloseNow() }()

		_, _, _ = conn.Read(r.Context())
	}))
	t.Cleanup(srv.Close)

	return srv
}
