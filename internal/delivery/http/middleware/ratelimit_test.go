package middleware_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/delivery/http/middleware"
	"github.com/nils-witt/universal-go-api/internal/domain"
)

func newLimitedEngine(l middleware.RateLimit) *gin.Engine {
	gin.SetMode(gin.TestMode)

	r := gin.New()
	auth := &fakeVerifier{principal: domain.Principal{Subject: "alice"}}
	proxy, _ := middleware.NewProxyAuth("", nil)
	limited := func(c *gin.Context) { c.Status(http.StatusNoContent) }
	r.GET("/anon", middleware.OnlyWrites(middleware.RateLimiter(l)), limited)
	r.POST("/anon", middleware.OnlyWrites(middleware.RateLimiter(l)), limited)
	r.POST("/authed", middleware.Authenticate(auth, proxy), middleware.RateLimiter(l), limited)

	return r
}

func hit(r http.Handler, method, path, remote string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(context.Background(), method, path, nil)
	req.RemoteAddr = remote
	req.Header.Set("Authorization", "Bearer x")

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)

	return rec
}

func TestRateLimiter(t *testing.T) {
	t.Parallel()
	// 2 at once, then one per minute.
	r := newLimitedEngine(middleware.RateLimit{PerMinute: 1, Burst: 2})
	for i := range 2 {
		if rec := hit(r, http.MethodPost, "/anon", "10.0.0.1:1"); rec.Code != http.StatusNoContent {
			t.Fatalf("request %d: %d", i, rec.Code)
		}
	}

	rec := hit(r, http.MethodPost, "/anon", "10.0.0.1:1")
	assertProblem(t, rec, http.StatusTooManyRequests)

	if s, err := strconv.Atoi(rec.Header().Get("Retry-After")); err != nil || s < 1 || s > 60 {
		t.Errorf("Retry-After = %q", rec.Header().Get("Retry-After"))
	}
	// Other callers have their own bucket; reads are not limited.
	if rec := hit(r, http.MethodPost, "/anon", "10.0.0.2:1"); rec.Code != http.StatusNoContent {
		t.Errorf("other address: %d", rec.Code)
	}

	if rec := hit(r, http.MethodGet, "/anon", "10.0.0.1:1"); rec.Code != http.StatusNoContent {
		t.Errorf("read: %d", rec.Code)
	}
}

func TestRateLimiter_PerPrincipal(t *testing.T) {
	t.Parallel()

	r := newLimitedEngine(middleware.RateLimit{PerMinute: 1, Burst: 1})
	if rec := hit(r, http.MethodPost, "/authed", "10.0.0.1:1"); rec.Code != http.StatusNoContent {
		t.Fatalf("first: %d", rec.Code)
	}
	// The same principal from another address shares the bucket.
	assertProblem(t, hit(r, http.MethodPost, "/authed", "10.0.0.9:1"), http.StatusTooManyRequests)
}

func TestRateLimiter_Disabled(t *testing.T) {
	t.Parallel()

	r := newLimitedEngine(middleware.RateLimit{})
	for range 50 {
		if rec := hit(r, http.MethodPost, "/anon", "10.0.0.1:1"); rec.Code != http.StatusNoContent {
			t.Fatalf("disabled limiter answered %d", rec.Code)
		}
	}
}
