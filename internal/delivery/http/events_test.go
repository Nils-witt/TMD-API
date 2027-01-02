package http_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"nilswitt.dev/tmd-kit/auth"

	httpdelivery "nilswitt.dev/tmd-api/internal/delivery/http"
	"nilswitt.dev/tmd-api/internal/testutil"
	"nilswitt.dev/tmd-api/internal/usecase"
)

type serverEvent struct {
	Type  string   `json:"type"`
	Types []string `json:"types"`
}

func newEventsEnv(t *testing.T) (testEnv, *usecase.ChangeFeed, string) {
	t.Helper()

	feed := usecase.NewChangeFeed()
	env := newEnvWithAdminGroup(t, adminGroup, func(d *httpdelivery.Deps) { d.Changes = feed })
	srv := httptest.NewServer(env.router)
	t.Cleanup(srv.Close)

	return env, feed, "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/v1/events"
}

func dialEvents(t *testing.T, url string, header http.Header) *websocket.Conn {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	conn, resp, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPHeader: header})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}

	if err != nil {
		t.Fatalf("dial: %v (response %+v)", err, resp)
	}

	t.Cleanup(func() { _ = conn.CloseNow() })

	return conn
}

func readEvent(t *testing.T, conn *websocket.Conn) serverEvent {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	_, data, err := conn.Read(ctx)
	if err != nil {
		t.Fatalf("read: %v", err)
	}

	var e serverEvent
	if err := json.Unmarshal(data, &e); err != nil {
		t.Fatal(err)
	}

	return e
}

func sendAuth(t *testing.T, conn *websocket.Conn, token string) {
	t.Helper()

	data, _ := json.Marshal(map[string]string{"type": "auth", "token": token})
	if err := conn.Write(t.Context(), websocket.MessageText, data); err != nil {
		t.Fatal(err)
	}
}

func TestEventsBearer(t *testing.T) {
	t.Parallel()
	env, feed, url := newEventsEnv(t)
	conn := dialEvents(t, url, nil)

	// Changes before authentication are held back, not lost.
	feed.Publish(entityMissions)
	sendAuth(t, conn, env.provider.Token(t, env.provider.Claims()))

	if e := readEvent(t, conn); e.Type != eventReady {
		t.Fatalf("first event = %+v, want ready", e)
	}

	if e := readEvent(t, conn); e.Type != eventChanged || !slices.Equal(e.Types, []string{entityMissions}) {
		t.Fatalf("event = %+v, want changed [missions]", e)
	}

	feed.Publish("tasks")

	if e := readEvent(t, conn); e.Type != eventChanged || !slices.Equal(e.Types, []string{"tasks"}) {
		t.Fatalf("event = %+v, want changed [tasks]", e)
	}

	feed.Resync()

	if e := readEvent(t, conn); e.Type != "resync" {
		t.Fatalf("event = %+v, want resync", e)
	}

	// A renewed token is accepted without a second ready.
	sendAuth(t, conn, env.provider.Token(t, env.provider.Claims()))
	feed.Publish("reports")

	if e := readEvent(t, conn); e.Type != eventChanged || !slices.Equal(e.Types, []string{"reports"}) {
		t.Fatalf("event = %+v, want changed [reports]", e)
	}
}

func TestEventsInvalidToken(t *testing.T) {
	t.Parallel()
	_, _, url := newEventsEnv(t)
	conn := dialEvents(t, url, nil)
	sendAuth(t, conn, "garbage")

	_, _, err := conn.Read(t.Context())
	if got := websocket.CloseStatus(err); got != 4401 {
		t.Fatalf("close status = %d (%v), want 4401", got, err)
	}
}

func TestEventsProxy(t *testing.T) {
	t.Parallel()
	_, feed, url := newEventsEnv(t)

	conn := dialEvents(t, url, http.Header{proxyHeader: {"jdoe"}})
	if e := readEvent(t, conn); e.Type != eventReady {
		t.Fatalf("first event = %+v, want ready", e)
	}

	feed.Publish(entityMissions)

	if e := readEvent(t, conn); e.Type != eventChanged {
		t.Fatalf("event = %+v, want changed", e)
	}
}

func TestEventsProxyUnknownUser(t *testing.T) {
	t.Parallel()
	env, _, _ := newEventsEnv(t)

	rec := env.get("/api/v1/events", "", proxyHeader, "nobody")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}

func TestEventsForeignOrigin(t *testing.T) {
	t.Parallel()
	_, _, url := newEventsEnv(t)

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()

	_, resp, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"https://evil.example.com"}}})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}

	if err == nil {
		t.Fatal("dial from a foreign origin succeeded")
	}

	if resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("response = %+v, want 403", resp)
	}
}

func TestEventsAllowedOrigin(t *testing.T) {
	t.Parallel()
	_, _, url := newEventsEnv(t)
	dialEvents(t, url, http.Header{"Origin": {"https://spa.example.com"}})
}

func TestEventsStreamLimit(t *testing.T) {
	t.Parallel()
	env := newEnvWithAdminGroup(t, adminGroup, func(d *httpdelivery.Deps) { d.MaxEventStreams = 1 })
	srv := httptest.NewServer(env.router)
	t.Cleanup(srv.Close)
	url := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/v1/events"
	header := http.Header{proxyHeader: {"jdoe"}}

	first := dialEvents(t, url, header)
	if e := readEvent(t, first); e.Type != eventReady {
		t.Fatalf("first stream: %+v", e)
	}

	second := dialEvents(t, url, header)

	_, _, err := second.Read(t.Context())
	if got := websocket.CloseStatus(err); got != 4429 {
		t.Fatalf("second stream close status = %d (%v), want 4429", got, err)
	}

	// Closing the first frees its slot.
	_ = first.Close(websocket.StatusNormalClosure, "")

	testutil.Eventually(t, 5*time.Second, "the slot to be freed", func() bool {
		third := dialEvents(t, url, header)

		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()

		_, data, err := third.Read(ctx)

		return err == nil && strings.Contains(string(data), "ready")
	})
}

func TestRateLimitedWrites(t *testing.T) {
	t.Parallel()
	env := newEnvWithAdminGroup(t, adminGroup, func(d *httpdelivery.Deps) {
		d.RateLimits.Writes.PerMinute, d.RateLimits.Writes.Burst = 1, 1
	})
	token := env.provider.Token(t, env.provider.Claims())

	put := func() int {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodPut, "/api/v1/me/preferences", strings.NewReader(`{}`))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")

		rec := httptest.NewRecorder()
		env.router.ServeHTTP(rec, req)

		return rec.Code
	}
	if code := put(); code == http.StatusTooManyRequests {
		t.Fatalf("first write limited")
	}

	if code := put(); code != http.StatusTooManyRequests {
		t.Fatalf("second write: %d, want 429", code)
	}
	// Reads stay unlimited.
	for range 3 {
		if rec := env.get(pathWhoami, token); rec.Code != http.StatusOK {
			t.Fatalf("read: %d", rec.Code)
		}
	}
}

// limitFailures allows two rejected credentials a minute, all from one
// address.
func limitFailures(d *httpdelivery.Deps) {
	d.AuthFailures = auth.NewFailureLimiter(auth.FailureConfig{PerMinute: 2}, func(*http.Request) (netip.Addr, bool) {
		return netip.MustParseAddr("203.0.113.7"), true
	})
}

func TestAuthFailuresLimited(t *testing.T) {
	t.Parallel()

	env := newEnvWithAdminGroup(t, adminGroup, limitFailures)
	token := env.provider.Token(t, env.provider.Claims())

	if rec := env.get(pathWhoami, token); rec.Code != http.StatusOK {
		t.Fatalf("valid token: %d", rec.Code)
	}

	for _, tt := range []struct {
		token string
		want  int
	}{
		{"guess-1", http.StatusUnauthorized},
		{"guess-2", http.StatusUnauthorized},
		{"guess-3", http.StatusTooManyRequests},
		{token, http.StatusOK},
	} {
		if rec := env.get(pathWhoami, tt.token); rec.Code != tt.want {
			t.Errorf("%.10s: %d, want %d", tt.token, rec.Code, tt.want)
		}
	}
}

// TestEventsAuthFailuresLimited tries tokens in the messages of event
// streams, which no middleware sees.
func TestEventsAuthFailuresLimited(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(newEnvWithAdminGroup(t, adminGroup, limitFailures).router)
	t.Cleanup(srv.Close)

	for _, tt := range []struct {
		token string
		want  websocket.StatusCode
	}{{"guess-1", 4401}, {"guess-2", 4401}, {"guess-3", 4429}} {
		conn := dialEvents(t, "ws"+strings.TrimPrefix(srv.URL, "http")+"/api/v1/events", nil)
		sendAuth(t, conn, tt.token)

		if _, _, err := conn.Read(t.Context()); websocket.CloseStatus(err) != tt.want {
			t.Errorf("%s: %v, want close status %d", tt.token, err, tt.want)
		}
	}
}
