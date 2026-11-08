package middleware_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/delivery/http/middleware"
	"github.com/nils-witt/universal-go-api/internal/delivery/http/problem"
	"github.com/nils-witt/universal-go-api/internal/domain"
)

const proxyHeader = "X-SSL-Client-DN"

type fakeVerifier struct {
	principal domain.Principal
	err       error
	gotToken  string

	userPrincipal domain.Principal
	userErr       error
	gotUsername   string
}

func (f *fakeVerifier) AuthenticateBearer(_ context.Context, raw string) (domain.Principal, error) {
	f.gotToken = raw
	return f.principal, f.err
}

func (f *fakeVerifier) AuthenticateUsername(_ context.Context, username string) (domain.Principal, error) {
	f.gotUsername = username
	return f.userPrincipal, f.userErr
}

func newEngine(v *fakeVerifier, extra ...gin.HandlerFunc) *gin.Engine {
	return newEngineWithHeader(v, proxyHeader, extra...)
}

func newEngineWithHeader(v *fakeVerifier, header string, extra ...gin.HandlerFunc) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	handlers := append([]gin.HandlerFunc{middleware.Authenticate(v, header)}, extra...)
	handlers = append(handlers, func(c *gin.Context) {
		p, _ := middleware.PrincipalFrom(c)
		c.String(http.StatusOK, p.Subject)
	})
	r.GET("/", handlers...)
	return r
}

func do(r http.Handler, authz string) *httptest.ResponseRecorder {
	return doDN(r, authz, "")
}

func doDN(r http.Handler, authz, subjectDN string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	if authz != "" {
		req.Header.Set("Authorization", authz)
	}
	if subjectDN != "" {
		req.Header.Set(proxyHeader, subjectDN)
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

func TestAuthenticate_BackendFailure(t *testing.T) {
	t.Parallel()
	v := &fakeVerifier{err: errors.New("db down")}
	assertProblem(t, do(newEngine(v), "Bearer abc"), http.StatusServiceUnavailable)

	v = &fakeVerifier{userErr: errors.New("ldap down")}
	assertProblem(t, doDN(newEngine(v), "", "CN=alice"), http.StatusServiceUnavailable)
}

func TestAuthenticate_ProxyHeader(t *testing.T) {
	t.Parallel()
	v := &fakeVerifier{
		principal:     domain.Principal{Subject: "bearer"},
		userPrincipal: domain.Principal{Subject: "proxy"},
	}
	rec := doDN(newEngine(v), "Bearer tok", "CN=alice,O=Example,C=DE")
	if rec.Code != http.StatusOK || rec.Body.String() != "proxy" {
		t.Fatalf("got %d %q", rec.Code, rec.Body.String())
	}
	if v.gotUsername != "alice" || v.gotToken != "" {
		t.Errorf("username %q, token %q", v.gotUsername, v.gotToken)
	}
}

func TestAuthenticate_ProxyHeaderNoFallback(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		dn      string
		userErr error
	}{
		"unknown user": {"CN=mallory", fmt.Errorf("%w: unknown", domain.ErrUnauthenticated)},
		"malformed DN": {"not a dn", nil},
		"no CN":        {"O=Example,C=DE", nil},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			v := &fakeVerifier{principal: domain.Principal{Subject: "bearer"}, userErr: tc.userErr}
			assertProblem(t, doDN(newEngine(v), "Bearer valid", tc.dn), http.StatusUnauthorized)
			if v.gotToken != "" {
				t.Error("bearer token must not be consulted when the proxy header is present")
			}
		})
	}
}

func TestAuthenticate_ProxyHeaderDisabled(t *testing.T) {
	t.Parallel()
	v := &fakeVerifier{principal: domain.Principal{Subject: "bearer"}}
	rec := doDN(newEngineWithHeader(v, ""), "Bearer tok", "CN=alice")
	if rec.Code != http.StatusOK || rec.Body.String() != "bearer" || v.gotUsername != "" {
		t.Fatalf("got %d %q (username %q)", rec.Code, rec.Body.String(), v.gotUsername)
	}
	// Without a bearer token the header alone must not authenticate.
	assertProblem(t, doDN(newEngineWithHeader(v, ""), "", "CN=alice"), http.StatusUnauthorized)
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

func TestAuthenticate_SetsActor(t *testing.T) {
	t.Parallel()
	v := &fakeVerifier{
		principal:     domain.Principal{Subject: "s", Username: "JDoe"},
		userPrincipal: domain.Principal{Subject: "s", Username: "svc-backup"},
	}
	actor := func(c *gin.Context) {
		a, _ := domain.ActorFrom(c.Request.Context())
		c.Header("X-Actor", a)
	}
	r := newEngine(v, actor)

	if rec := do(r, "Bearer tok"); rec.Header().Get("X-Actor") != "jdoe" {
		t.Errorf("bearer actor = %q, want normalised username", rec.Header().Get("X-Actor"))
	}
	if rec := doDN(r, "", "CN=svc-backup"); rec.Header().Get("X-Actor") != "svc-backup" {
		t.Errorf("proxy actor = %q", rec.Header().Get("X-Actor"))
	}
}
