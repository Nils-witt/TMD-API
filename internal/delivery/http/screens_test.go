package http_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"nilswitt.dev/tmd-kit/screentoken"

	httpdelivery "nilswitt.dev/tmd-api/internal/delivery/http"
	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/testutil"
	"nilswitt.dev/tmd-api/internal/usecase"
)

const (
	overlayID     = "0196f3a0-0000-7000-8000-0000000000aa"
	pathScreen    = "/api/v1/screen"
	pathScreens   = "/api/v1/screens"
	pathMissions  = "/api/v1/missions"
	testUserAgent = "wall-display"
)

// screen is a registered screen of the test server.
type screen struct {
	e                    entityEnv
	id, name, credential string
}

// withScreens serves screens, their overlay tokens signed with a new key.
func withScreens(t *testing.T, d *httpdelivery.Deps, repo usecase.ScreenRepository, missions usecase.ScreenMissions) {
	t.Helper()

	key, _ := newKey(t)

	issuer, err := screentoken.NewIssuer(key)
	if err != nil {
		t.Fatal(err)
	}

	if d.ScreenKey, err = screentoken.KeyHandler(key); err != nil {
		t.Fatal(err)
	}

	d.Screens = usecase.NewScreenService(usecase.ScreenDeps{
		Screens: repo, Access: d.Identity, Missions: missions, Tokens: issuer, Log: slog.New(slog.DiscardHandler),
	})
}

func (e entityEnv) registerScreen() screen {
	e.t.Helper()

	// Anonymous: neither a token nor a client certificate.
	req := httptest.NewRequestWithContext(e.t.Context(), http.MethodPost, pathScreens+"/register", http.NoBody)
	req.Header.Set("User-Agent", testUserAgent)

	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)

	v := expect(e.t, rec, http.StatusCreated)

	return screen{
		e: e, id: testutil.As[string](e.t, v["id"]), name: testutil.As[string](e.t, v["name"]),
		credential: testutil.As[string](e.t, v["credential"]),
	}
}

// request sends a request with the screen's credential.
func (s screen) request(method, path string, status int) map[string]any {
	s.e.t.Helper()

	req := httptest.NewRequestWithContext(s.e.t.Context(), method, path, strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+s.credential)
	req.Header.Set("Content-Type", "application/json")

	rec := httptest.NewRecorder()
	s.e.router.ServeHTTP(rec, req)

	return expect(s.e.t, rec, status)
}

func (s screen) linkPath() string  { return pathScreens + "/" + s.id + "/link" }
func (s screen) statePath() string { return pathScreens + "/" + s.id + "/state" }

func linkBody(d time.Duration, more string) string {
	return fmt.Sprintf(`{"expires_at":%q%s}`, time.Now().Add(d).UTC().Format(time.RFC3339Nano), more)
}

// newMission creates a mission as the admin in their session, or that of header.
func (e entityEnv) newMission(headers ...string) string {
	e.t.Helper()

	return testutil.As[string](e.t, e.json(true, http.MethodPost, pathMissions,
		`{"occurred_event":"Fire"}`, http.StatusCreated, headers...)["id"])
}

func TestScreenPairing(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)
	s := e.registerScreen()

	if !strings.HasPrefix(s.credential, domain.ScreenCredentialPrefix) || len(s.name) != 7 {
		t.Fatalf("registered %+v", s)
	}

	// Unlinked it learns its name and nothing else.
	if v := s.request(http.MethodGet, pathScreen, 200); v["link"] != nil || v["name"] != s.name {
		t.Errorf("unlinked screen %v", v)
	}

	for _, path := range []string{pathMissions, "/api/v1/instances", pathWhoami, pathScreens, pathUsers} {
		s.request(http.MethodGet, path, http.StatusForbidden)
	}

	// The operator function lacks screens.control, a wrong credential fails.
	wantDetail(t, e.json(false, http.MethodGet, pathScreens, "", 403), domain.PermissionScreensControl)
	wantDetail(t, e.json(false, http.MethodPost, s.linkPath(), linkBody(time.Hour, ""), 403), domain.PermissionScreensControl)
	screen{e: e, credential: s.credential + "x"}.request(http.MethodGet, pathScreen, http.StatusUnauthorized)
	e.json(true, http.MethodGet, pathScreen, "", http.StatusForbidden) // only for screens

	list := e.json(true, http.MethodGet, pathScreens, "", 200)
	if items := testutil.As[[]any](t, list["screens"]); len(items) != 1 || list["link_max_seconds"] != float64(720*3600) {
		t.Fatalf("list %v", list)
	}

	for name, body := range map[string]string{
		"in the past": linkBody(-time.Minute, ""), "too long": linkBody(721*time.Hour, ""), "without an end": `{}`,
		"no time": `{"expires_at":"tomorrow"}`,
	} {
		if v := e.json(true, http.MethodPost, s.linkPath(), body, 400); !strings.Contains(testutil.As[string](t, v["detail"]), "expires_at") {
			t.Errorf("%s: %v", name, v)
		}
	}

	e.json(true, http.MethodPatch, s.linkPath(), linkBody(time.Hour, ""), 409)
	e.json(true, http.MethodPatch, s.statePath(), `{"map":null}`, 409)
	e.json(true, http.MethodPost, s.linkPath(), linkBody(time.Hour, ""), 200)
	e.json(true, http.MethodPost, s.linkPath(), linkBody(time.Hour, ""), 409)

	mission := e.newMission()
	if v := s.request(http.MethodGet, pathMissions+"/"+mission, 200); v["id"] != mission {
		t.Errorf("mission %v", v)
	}

	e.json(true, http.MethodPatch, s.statePath(), `{"selection":{"mission_id":"`+mission+`"}}`, 200)
	e.json(true, http.MethodDelete, s.linkPath(), "", 204)
	e.json(true, http.MethodDelete, s.linkPath(), "", 409)
	s.request(http.MethodGet, pathMissions, http.StatusForbidden)

	// Nothing sent before is left for the next link.
	v := e.json(true, http.MethodPost, s.linkPath(), linkBody(time.Hour, ""), 200)
	state := testutil.As[map[string]any](t, testutil.As[map[string]any](t, v["link"])["state"])

	if state["selection"] != nil || state["layout"] != nil || state["map"] != nil {
		t.Errorf("state after linking again %v", state)
	}
}

// TestScreenReadsOnly tries every route of the API with the credential of a
// linked screen that may see all a screen can: whatever changes something,
// and every route that is not meant for screens, is refused.
func TestScreenReadsOnly(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)
	s := e.registerScreen()
	mission := e.newMission()
	e.json(true, http.MethodPost, s.linkPath(), linkBody(time.Hour, `,"patients":true,"messages":true`), 200)

	perms := testutil.As[[]any](t, s.request(http.MethodGet, pathScreen, 200)["permissions"])
	if want := []any{"messages.view", "messages.view_all", "missions.view", "patients.view", "sketches.view", "units.view"}; !slices.Equal(perms, want) {
		t.Errorf("permissions %v, want %v", perms, want)
	}

	for _, path := range []string{
		pathMissions, "/api/v1/log-entries?mission=" + mission, "/api/v1/tasks?mission=" + mission, "/api/v1/mission-units?mission=" + mission, "/api/v1/units",
		"/api/v1/sketch-shapes", "/api/v1/patients", "/api/v1/messages", "/api/v1/scopes", "/api/v1/map-styles", pathWMTSLayers,
		"/api/v1/scope-map-settings", "/api/v1/service-urls", "/api/v1/uhs", "/api/v1/message-tags", "/api/v1/message-settings",
	} {
		s.request(http.MethodGet, path, 200)
	}

	for _, path := range []string{
		pathWhoami, pathUsers, "/api/v1/audit-log", "/api/v1/reports", "/api/v1/layouts", pathScreens,
		"/api/v1/sessions", "/api/v1/user-functions", "/api/v1/missions/search",
	} {
		s.request(http.MethodGet, path, http.StatusForbidden)
	}

	open := []string{"/health", "/ready", "/docs", "/auth/config", "/auth/backchannel-logout", "/api/version", "/api/status", pathScreens + "/register"}

	for _, r := range e.router.Routes() {
		if r.Method == http.MethodGet || r.Method == http.MethodHead || slices.Contains(open, r.Path) {
			continue
		}

		path := strings.NewReplacer(":id", missingID, ":fid", missingID, ":name", "x").Replace(r.Path)
		req := httptest.NewRequestWithContext(t.Context(), r.Method, path, strings.NewReader(`{}`))
		req.Header.Set("Authorization", "Bearer "+s.credential)

		rec := httptest.NewRecorder()
		e.router.ServeHTTP(rec, req)

		if rec.Code != http.StatusForbidden && rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s answered a screen %d", r.Method, r.Path, rec.Code)
		}
	}
}

func TestScreenScopes(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)
	north := testutil.As[string](t, e.json(true, http.MethodPost, "/api/v1/scopes", `{"name":"North"}`, 201)["id"])
	inNorth := []string{sessionHeader, e.startSession(true, domain.AllPermissionsFunctionID, north)}
	northMission, globalMission := e.newMission(inNorth...), e.newMission()

	s := e.registerScreen()
	v := e.json(true, http.MethodPost, s.linkPath(), linkBody(time.Hour, ""), 200, inNorth...)

	if scope := testutil.As[map[string]any](t, testutil.As[map[string]any](t, v["link"])["scope"]); scope["id"] != north {
		t.Fatalf("linked %v", v)
	}

	s.request(http.MethodGet, pathMissions+"/"+northMission, 200)
	s.request(http.MethodGet, pathMissions+"/"+globalMission, http.StatusNotFound)

	// For the operators of another scope it does not exist.
	if list := testutil.As[[]any](t, e.json(true, http.MethodGet, pathScreens, "", 200)["screens"]); len(list) != 0 {
		t.Errorf("Global lists %v", list)
	}

	e.json(true, http.MethodPost, s.linkPath(), linkBody(time.Hour, ""), 404)
	e.json(true, http.MethodPatch, s.linkPath(), linkBody(time.Hour, ""), 404)
	e.json(true, http.MethodPatch, s.statePath(), `{"layout":null}`, 404)
	e.json(true, http.MethodDelete, s.linkPath(), "", 404)

	// Only a mission the screen can load may be sent.
	e.json(true, http.MethodPatch, s.statePath(), `{"selection":{"mission_id":"`+globalMission+`"}}`, 422, inNorth...)
	e.json(true, http.MethodPatch, s.statePath(), `{"selection":{"mission_id":"`+northMission+`"}}`, 200, inNorth...)
}

// TestScreenSwitches lets an operator show only what they may see.
func TestScreenSwitches(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)
	fnPath := "/api/v1/user-functions/" + operatorFunctionID + "/permissions"
	e.json(true, http.MethodPut, fnPath, `{"permissions":["missions.view","units.view","sketches.view","screens.control"]}`, 200)

	s := e.registerScreen()
	wantDetail(t, e.json(false, http.MethodPost, s.linkPath(), linkBody(time.Hour, `,"patients":true`), 403), domain.PermissionPatientsView)
	wantDetail(t, e.json(false, http.MethodPost, s.linkPath(), linkBody(time.Hour, `,"messages":true`), 403), domain.PermissionMessagesViewAll)
	e.json(false, http.MethodPost, s.linkPath(), linkBody(time.Hour, ""), 200)
	s.request(http.MethodGet, "/api/v1/patients", http.StatusForbidden)
	s.request(http.MethodGet, "/api/v1/messages", http.StatusForbidden)

	e.json(true, http.MethodPatch, s.linkPath(), `{"patients":true}`, 200)
	s.request(http.MethodGet, "/api/v1/patients", 200)

	// Renewing needs no permission for what is on already; turning it off
	// neither.
	e.json(false, http.MethodPatch, s.linkPath(), linkBody(2*time.Hour, `,"patients":true`), 200)
	e.json(false, http.MethodPatch, s.linkPath(), `{"patients":false}`, 200)
	s.request(http.MethodGet, "/api/v1/patients", http.StatusForbidden)
}

func TestScreenState(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)
	s := e.registerScreen()
	e.json(true, http.MethodPost, s.linkPath(), linkBody(time.Hour, ""), 200)

	if v := s.request(http.MethodGet, pathScreen+"/overlay-token", 200); v["token"] != nil {
		t.Errorf("a token without a map view: %v", v)
	}

	for name, body := range map[string]string{
		"layout without widgets": `{"layout":{"name":"x"}}`,
		"layout too large":       `{"layout":{"widgets":["` + strings.Repeat("x", 256<<10) + `"]}}`,
		"bad mission":            `{"selection":{"mission_id":"x"}}`,
		"latitude":               `{"map":{"latitude":91,"longitude":0,"zoom":3,"overlays":[]}}`,
		"overlay id":             `{"map":{"latitude":1,"longitude":0,"zoom":3,"overlays":[{"id":"x","opacity":1}]}}`,
		"opacity":                `{"map":{"latitude":1,"longitude":0,"zoom":3,"overlays":[{"id":"` + overlayID + `","opacity":2}]}}`,
		"overlay twice": `{"map":{"latitude":1,"longitude":0,"zoom":3,"overlays":[{"id":"` + overlayID + `","opacity":1},{"id":"` +
			strings.ToUpper(overlayID) + `","opacity":1}]}}`,
		"unknown field": `{"monitor":1}`,
	} {
		rec := e.do(true, http.MethodPatch, s.statePath(), "application/json", strings.NewReader(body))
		if rec.Code != http.StatusBadRequest && rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}

	e.json(true, http.MethodPatch, s.statePath(), `{"layout":{"widgets":[{"type":"missions"}]}}`, 200)
	e.json(true, http.MethodPatch, s.statePath(),
		`{"map":{"latitude":51.5,"longitude":7.4,"zoom":12.5,"overlays":[{"id":"`+overlayID+`","opacity":0.5}],"sent_at":"2001-01-01T00:00:00Z"}}`, 200)

	// Each send changes its own part only.
	state := testutil.As[map[string]any](t, testutil.As[map[string]any](t, s.request(http.MethodGet, pathScreen, 200)["link"])["state"])

	// The API says when, not the operator.
	view := testutil.As[map[string]any](t, state["map"])
	if at, err := time.Parse(time.RFC3339, testutil.As[string](t, view["sent_at"])); err != nil || time.Since(at) > time.Minute {
		t.Errorf("map sent at %v (%v)", view["sent_at"], err)
	}

	delete(view, "sent_at")

	if got, _ := json.Marshal(state); string(got) != `{"layout":{"widgets":[{"type":"missions"}]},"map":{"latitude":51.5,"longitude":7.4,`+
		`"overlays":[{"id":"`+overlayID+`","opacity":0.5}],"zoom":12.5},"selection":null}` {
		t.Errorf("state %s", got)
	}

	raw := testutil.As[string](t, s.request(http.MethodGet, pathScreen+"/overlay-token", 200)["token"])
	srv := httptest.NewServer(e.router)
	t.Cleanup(srv.Close)

	verifier, err := screentoken.NewVerifier(screentoken.Options{KeyURL: srv.URL + screentoken.KeyPath})
	if err != nil {
		t.Fatal(err)
	}

	grant, err := verifier.Verify(t.Context(), raw)
	if err != nil || grant.Screen != s.id || grant.User != dirJDoe || !slices.Equal(grant.Maps, []string{overlayID}) {
		t.Errorf("grant %+v (%v)", grant, err)
	}

	e.json(true, http.MethodPatch, s.statePath(), `{"map":null}`, 200)

	if v := s.request(http.MethodGet, pathScreen+"/overlay-token", 200); v["token"] != nil {
		t.Errorf("a token after the map was cleared: %v", v)
	}
}

func TestScreenAudit(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)
	s := e.registerScreen()
	e.json(true, http.MethodPost, s.linkPath(), linkBody(time.Hour, ""), 200)
	e.json(true, http.MethodPatch, s.statePath(), `{"layout":{"widgets":[]}}`, 200)
	e.json(true, http.MethodPatch, s.statePath(), `{"layout":{"widgets":[]}}`, 200) // changes nothing
	e.json(true, http.MethodDelete, s.linkPath(), "", 204)

	entries, err := e.audit.List(t.Context(), domain.AuditFilter{EntityType: domain.EntityScreens, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}

	if len(entries) != 3 {
		t.Fatalf("%d entries: %+v", len(entries), entries)
	}

	for i, field := range []string{"scope", "layout", "scope"} {
		entry := entries[i]
		if _, ok := entry.Changes[field]; !ok && field == "layout" {
			t.Errorf("entry %d does not tell the %s: %+v", i, field, entry)
		}

		if entry.Actor != userJDoe || entry.EntityID != s.id || entry.FunctionID == "" || len(entry.Changes) == 0 {
			t.Errorf("entry %d: %+v", i, entry)
		}
	}

	if raw, _ := json.Marshal(entries); strings.Contains(string(raw), s.credential) || strings.Contains(string(raw), "credential") {
		t.Errorf("the audit log tells the credential: %s", raw)
	}
}

func TestScreenEvents(t *testing.T) {
	t.Parallel()
	e := newEntityEnv(t)
	srv := httptest.NewServer(e.router)
	t.Cleanup(srv.Close)

	url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/v1/events"
	s := e.registerScreen()

	conn := dialEvents(t, url, nil)
	sendAuth(t, conn, s.credential)

	if ev := readEvent(t, conn); ev.Type != eventReady {
		t.Fatalf("first event %+v", ev)
	}

	// Unlinked it is told of screens only.
	e.changes.Publish(entityMissions)
	e.changes.Publish("screens")

	if ev := readEvent(t, conn); !slices.Equal(ev.Types, []string{"screens"}) {
		t.Fatalf("unlinked screen got %+v", ev)
	}

	e.json(true, http.MethodPost, s.linkPath(), linkBody(time.Hour, ""), 200)
	e.changes.Publish("screens")
	readEvent(t, conn)
	e.changes.Publish(entityMissions)

	if ev := readEvent(t, conn); !slices.Equal(ev.Types, []string{entityMissions}) {
		t.Fatalf("linked screen got %+v", ev)
	}

	// A shorter link ends the stream in time, without a change announced.
	e.json(true, http.MethodPatch, s.linkPath(), linkBody(time.Second, ""), 200)
	e.changes.Publish("screens")
	readEvent(t, conn)
	wantScreenClose(t, conn)
	s.request(http.MethodGet, pathMissions, http.StatusForbidden)

	e.json(true, http.MethodPost, s.linkPath(), linkBody(time.Hour, ""), 200)

	conn = dialEvents(t, url, nil)
	sendAuth(t, conn, s.credential)
	readEvent(t, conn)
	e.json(true, http.MethodDelete, s.linkPath(), "", 204)
	e.changes.Publish("screens")
	wantScreenClose(t, conn)
}

func wantScreenClose(t *testing.T, conn *websocket.Conn) {
	t.Helper()

	_, data, err := conn.Read(t.Context())

	ce, ok := errors.AsType[websocket.CloseError](err)
	if !ok || ce.Code != 4403 || ce.Reason != "screen_unlinked" {
		t.Fatalf("stream ended with %v (read %s), want 4403 screen_unlinked", err, data)
	}
}
