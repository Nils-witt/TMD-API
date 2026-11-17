package http_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	httpdelivery "github.com/nils-witt/universal-go-api/internal/delivery/http"
	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

const overlayID = "0196f3a0-0000-7000-8000-000000000001"

// fakeOverlaySource offers one overlay whose tiles are contentType images.
type fakeOverlaySource struct {
	err         error
	contentType string
	coord       domain.TileCoord
}

func (f *fakeOverlaySource) List(context.Context) ([]domain.Overlay, error) {
	return []domain.Overlay{{ID: overlayID, Name: "Flood", Description: "2026"}}, f.err
}

func (f *fakeOverlaySource) Bounds(_ context.Context, id string) (domain.OverlayBounds, error) {
	if id != overlayID {
		return domain.OverlayBounds{}, usecase.ErrOverlayNotFound
	}
	return domain.OverlayBounds{West: 7, South: 50, East: 8, North: 51, MinZoom: 4, MaxZoom: 18}, f.err
}

func (f *fakeOverlaySource) Tile(_ context.Context, _ string, c domain.TileCoord, cond usecase.TileConditions) (usecase.Tile, error) {
	f.coord = c
	if cond.IfNoneMatch == `"v1"` {
		return usecase.Tile{ETag: `"v1"`, NotModified: true}, nil
	}
	return usecase.Tile{
		Body: io.NopCloser(strings.NewReader("png")), ContentType: f.contentType,
		ETag: `"v1"`, CacheControl: "max-age=60",
	}, f.err
}

// newOverlayEnv serves src's overlay, granted to everyone unless
// adminOnly.
func newOverlayEnv(t *testing.T, src *fakeOverlaySource, adminOnly ...bool) testEnv {
	t.Helper()
	access := newMemOverlayAccess()
	if len(adminOnly) == 0 || !adminOnly[0] {
		access.rules[overlayID] = domain.OverlayAccess{OverlayID: overlayID, Everyone: true}
	}
	users := newMemRepo()
	return newEnvWithUsers(t, adminGroup, users, func(d *httpdelivery.Deps) {
		if src != nil {
			d.Overlays = usecase.NewOverlayService(src)
		}
		d.OverlayAccess = usecase.NewOverlayAccessService(access, users)
	})
}

func getAs(env testEnv, target string, headers ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, target, nil)
	req.Header.Set(proxyHeader, "CN=svc-backup,O=Example")
	req.Header.Set(sessionHeader, svcSession(env))
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	env.router.ServeHTTP(rec, req)
	return rec
}

func TestOverlays_Disabled(t *testing.T) {
	t.Parallel()
	env := newOverlayEnv(t, nil)
	if rec := getAs(env, "/api/v1/overlays"); rec.Code != 200 || rec.Body.String() != `{"enabled":false,"overlays":[]}` {
		t.Errorf("list = %d %s", rec.Code, rec.Body)
	}
	if rec := getAs(env, "/api/v1/overlays/"+overlayID+"/tiles/1/0/0"); rec.Code != 404 {
		t.Errorf("tile = %d, want 404", rec.Code)
	}
}

func TestOverlays_Proxy(t *testing.T) {
	t.Parallel()
	src := &fakeOverlaySource{contentType: "image/png"}
	env := newOverlayEnv(t, src)

	if rec := getAs(env, "/api/v1/overlays"); rec.Code != 200 ||
		rec.Body.String() != `{"enabled":true,"overlays":[{"id":"`+overlayID+`","name":"Flood","description":"2026"}]}` {
		t.Errorf("list = %d %s", rec.Code, rec.Body)
	}
	if rec := getAs(env, "/api/v1/overlays/"+overlayID+"/bounds"); rec.Code != 200 ||
		rec.Body.String() != `{"west":7,"south":50,"east":8,"north":51,"min_zoom":4,"max_zoom":18}` {
		t.Errorf("bounds = %d %s", rec.Code, rec.Body)
	}
	if rec := getAs(env, "/api/v1/overlays/not-a-uuid/bounds"); rec.Code != 404 {
		t.Errorf("bounds of a bad id = %d, want 404", rec.Code)
	}

	rec := getAs(env, "/api/v1/overlays/"+overlayID+"/tiles/5/16/10.png")
	if rec.Code != 200 || rec.Body.String() != "png" || rec.Header().Get("Content-Type") != "image/png" ||
		rec.Header().Get("ETag") != `"v1"` || rec.Header().Get("Cache-Control") != "max-age=60" ||
		src.coord != (domain.TileCoord{Z: 5, X: 16, Y: 10}) {
		t.Errorf("tile = %d %q %v (coord %+v)", rec.Code, rec.Body, rec.Header(), src.coord)
	}
	if rec := getAs(env, "/api/v1/overlays/"+overlayID+"/tiles/5/16/10", "If-None-Match", `"v1"`); rec.Code != 304 {
		t.Errorf("conditional tile = %d, want 304", rec.Code)
	}
	for _, path := range []string{"/tiles/1/2/0", "/tiles/x/0/0", "/tiles/31/0/0"} {
		if rec := getAs(env, "/api/v1/overlays/"+overlayID+path); rec.Code != 400 {
			t.Errorf("%s = %d, want 400", path, rec.Code)
		}
	}
}

func TestOverlays_Errors(t *testing.T) {
	t.Parallel()
	// A tile that is not an image is not passed on.
	env := newOverlayEnv(t, &fakeOverlaySource{contentType: "text/html"})
	if rec := getAs(env, "/api/v1/overlays/"+overlayID+"/tiles/1/0/0"); rec.Code != 502 || rec.Header().Get("ETag") != "" {
		t.Errorf("html tile = %d %v, want 502 without validators", rec.Code, rec.Header())
	}
	env = newOverlayEnv(t, &fakeOverlaySource{err: errors.New("dial tcp: refused")})
	rec := getAs(env, "/api/v1/overlays")
	if rec.Code != 502 || strings.Contains(rec.Body.String(), "dial") {
		t.Errorf("unreachable list = %d %s, want 502 without the cause", rec.Code, rec.Body)
	}
	// The tiles need credentials like every other /api/v1 route.
	anon := httptest.NewRecorder()
	env.router.ServeHTTP(anon, httptest.NewRequest(http.MethodGet, "/api/v1/overlays/"+overlayID+"/tiles/1/0/0", nil))
	if anon.Code != 401 {
		t.Errorf("anonymous tile = %d, want 401", anon.Code)
	}
}

func TestOverlays_Access(t *testing.T) {
	t.Parallel()
	env := newOverlayEnv(t, &fakeOverlaySource{contentType: "image/png"}, true)
	admin := env.provider.Token(t, env.provider.Claims())
	send := func(method, body string) {
		t.Helper()
		req := httptest.NewRequest(method, "/api/v1/overlay-access/"+overlayID, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+admin)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		env.router.ServeHTTP(rec, req)
		if rec.Code/100 != 2 {
			t.Fatalf("%s %s = %d %s", method, body, rec.Code, rec.Body)
		}
	}
	// sees reports whether svc-backup (groups services, backup) sees the
	// overlay in the list, its bounds and its tiles.
	sees := func() bool {
		t.Helper()
		listed := strings.Contains(getAs(env, "/api/v1/overlays").Body.String(), overlayID)
		bounds := getAs(env, "/api/v1/overlays/"+overlayID+"/bounds").Code
		tile := getAs(env, "/api/v1/overlays/"+overlayID+"/tiles/1/0/0").Code
		if listed != (bounds == 200) || listed != (tile == 200) {
			t.Fatalf("listed %v, bounds %d, tile %d", listed, bounds, tile)
		}
		return listed
	}
	adminSees := func() bool {
		t.Helper()
		return strings.Contains(env.get("/api/v1/overlays", admin).Body.String(), overlayID) &&
			env.get("/api/v1/overlays/"+overlayID+"/bounds", admin).Code == 200
	}

	// Without a grant only the admin group sees an overlay.
	if sees() {
		t.Error("an overlay without a grant is shown to svc-backup")
	}
	if !adminSees() {
		t.Error("the admin group does not see an overlay without a grant")
	}
	for _, tc := range []struct {
		body string
		want bool
	}{
		{`{"everyone":true,"users":[],"groups":[]}`, true},
		{`{"everyone":false,"users":[],"groups":["ops"]}`, false},
		{`{"everyone":false,"users":[],"groups":["backup"]}`, true},
		{`{"everyone":false,"users":["` + svcID + `"],"groups":[]}`, true},
		{`{"everyone":false,"users":["` + jdoeID + `"],"groups":[]}`, false},
		{`{"everyone":false,"users":[],"groups":[]}`, false},
	} {
		send(http.MethodPut, tc.body)
		if got := sees(); got != tc.want {
			t.Errorf("granted %s: svc-backup sees it = %v, want %v", tc.body, got, tc.want)
		}
		if !adminSees() {
			t.Errorf("granted %s: the admin group does not see it", tc.body)
		}
	}
	send(http.MethodPut, `{"everyone":true,"users":[],"groups":[]}`)
	send(http.MethodDelete, "")
	if sees() {
		t.Error("svc-backup sees a revoked overlay")
	}
}
