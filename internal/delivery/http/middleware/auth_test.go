package middleware_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/delivery/http/middleware"
	"github.com/nils-witt/universal-go-api/internal/delivery/http/problem"
	"github.com/nils-witt/universal-go-api/internal/domain"
)

type fakeVerifier struct {
	principal domain.Principal
	err       error
	gotToken  string
}

func (f *fakeVerifier) Verify(_ context.Context, raw string) (domain.Principal, error) {
	f.gotToken = raw
	return f.principal, f.err
}

func newEngine(v *fakeVerifier, extra ...gin.HandlerFunc) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	handlers := append([]gin.HandlerFunc{middleware.Authenticate(v)}, extra...)
	handlers = append(handlers, func(c *gin.Context) {
		p, _ := middleware.PrincipalFrom(c)
		c.String(http.StatusOK, p.Subject)
	})
	r.GET("/", handlers...)
	return r
}

func do(r http.Handler, authz string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	if authz != "" {
		req.Header.Set("Authorization", authz)
	}
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func TestAuthenticate_MissingOrMalformedHeader(t *testing.T) {
	t.Parallel()
	for _, h := range []string{"", "Bearer", "Bearer   ", "Basic abc", "token"} {
		t.Run(fmt.Sprintf("%q", h), func(t *testing.T) {
			t.Parallel()
			rec := do(newEngine(&fakeVerifier{}), h)
			assertProblem(t, rec, http.StatusUnauthorized)
			if got := rec.Header().Get("WWW-Authenticate"); got != "Bearer" {
				t.Errorf("WWW-Authenticate = %q", got)
			}
		})
	}
}

func TestAuthenticate_InvalidToken(t *testing.T) {
	t.Parallel()
	v := &fakeVerifier{err: fmt.Errorf("%w: bad sig", domain.ErrUnauthenticated)}
	rec := do(newEngine(v), "Bearer abc")
	assertProblem(t, rec, http.StatusUnauthorized)
	if got := rec.Header().Get("WWW-Authenticate"); got != `Bearer error="invalid_token"` {
		t.Errorf("WWW-Authenticate = %q", got)
	}
}

func TestAuthenticate_ValidToken(t *testing.T) {
	t.Parallel()
	v := &fakeVerifier{principal: domain.Principal{Subject: "u1"}}
	rec := do(newEngine(v), "bearer tok123")
	if rec.Code != http.StatusOK || rec.Body.String() != "u1" {
		t.Fatalf("got %d %q", rec.Code, rec.Body.String())
	}
	if v.gotToken != "tok123" {
		t.Errorf("verifier got token %q", v.gotToken)
	}
}

func TestRequireGroup(t *testing.T) {
	t.Parallel()
	v := &fakeVerifier{principal: domain.Principal{Subject: "u1", Groups: []string{"users"}}}

	if rec := do(newEngine(v, middleware.RequireGroup("users")), "Bearer x"); rec.Code != http.StatusOK {
		t.Errorf("member: got %d", rec.Code)
	}
	rec := do(newEngine(v, middleware.RequireGroup("admins")), "Bearer x")
	assertProblem(t, rec, http.StatusForbidden)
}

func assertProblem(t *testing.T, rec *httptest.ResponseRecorder, status int) {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, want %d (body %s)", rec.Code, status, rec.Body)
	}
	if ct := rec.Header().Get("Content-Type"); ct != problem.ContentType {
		t.Errorf("Content-Type = %q", ct)
	}
	var d problem.Details
	if err := json.Unmarshal(rec.Body.Bytes(), &d); err != nil {
		t.Fatalf("decoding problem: %v", err)
	}
	if d.Status != status || d.Title == "" {
		t.Errorf("unexpected problem: %+v", d)
	}
}
