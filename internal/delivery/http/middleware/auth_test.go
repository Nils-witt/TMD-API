package middleware_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"

	"github.com/gin-gonic/gin"

	"nilswitt.dev/tmd-kit/proxyauth"

	"nilswitt.dev/tmd-api/internal/delivery/http/middleware"
	"nilswitt.dev/tmd-api/internal/delivery/http/problem"
	"nilswitt.dev/tmd-api/internal/domain"
)

const (
	proxyHeader  = "X-SSL-Client-CN"
	subjectProxy = "proxy"
)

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

func (f *fakeVerifier) AuthenticateCertificate(_ context.Context, username string) (domain.Principal, error) {
	f.gotUsername = username
	return f.userPrincipal, f.userErr
}

// newProxy accepts header from httptest's requests, which come from 192.0.2.1.
func newProxy(header string) proxyauth.Authenticator {
	proxy, err := proxyauth.New(proxyauth.Config{
		Header: header, TrustedProxies: proxyauth.Prefixes{netip.MustParsePrefix("192.0.2.0/24")},
	}, nil)
	if err != nil {
		panic(err)
	}

	return proxy
}

func newEngine(v *fakeVerifier, extra ...gin.HandlerFunc) *gin.Engine {
	return newEngineWithHeader(v, proxyHeader, extra...)
}

func newEngineWithHeader(v *fakeVerifier, header string, extra ...gin.HandlerFunc) *gin.Engine {
	gin.SetMode(gin.TestMode)

	r := gin.New()

	handlers := append([]gin.HandlerFunc{middleware.Authenticate(v, newProxy(header), nil, nil)}, extra...)
	handlers = append(handlers, func(c *gin.Context) {
		p, _ := middleware.PrincipalFrom(c)
		c.String(http.StatusOK, p.Subject)
	})
	r.GET("/", handlers...)

	return r
}

func do(r http.Handler, authz string) *httptest.ResponseRecorder {
	return doCN(r, authz, "")
}

func doCN(r http.Handler, authz, commonName string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/", nil)
	if authz != "" {
		req.Header.Set("Authorization", authz)
	}

	if commonName != "" {
		req.Header.Set(proxyHeader, commonName)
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

func TestAuthenticate_ReadOnly(t *testing.T) {
	t.Parallel()

	gin.SetMode(gin.TestMode)

	const missions = "/api/v1/missions"

	readOnly := domain.Principal{Subject: "u1", ReadOnly: true}
	full := domain.Principal{Subject: "u1"}

	engine := func(p domain.Principal) *gin.Engine {
		v := &fakeVerifier{principal: p}
		r := gin.New()
		ok := func(c *gin.Context) { c.Status(http.StatusOK) }
		authn := middleware.Authenticate(v, proxyauth.Authenticator{}, nil, nil)

		for _, path := range []string{missions, "/api/tokens/:id", "/api/mcp-tokens", "/api/service-accounts/:name/tokens"} {
			r.Handle(http.MethodGet, path, authn, ok)
			r.Handle(http.MethodHead, path, authn, ok)
			r.Handle(http.MethodPost, path, authn, ok)
		}

		return r
	}

	tests := []struct {
		name      string
		principal domain.Principal
		method    string
		path      string
		want      int
	}{
		{name: "read-only get", principal: readOnly, method: http.MethodGet, path: missions, want: http.StatusOK},
		{name: "read-only head", principal: readOnly, method: http.MethodHead, path: missions, want: http.StatusOK},
		{name: "read-only post", principal: readOnly, method: http.MethodPost, path: missions, want: http.StatusForbidden},
		{name: "read-only api token", principal: readOnly, method: http.MethodGet, path: "/api/tokens/t1", want: http.StatusForbidden},
		{name: "read-only mcp tokens", principal: readOnly, method: http.MethodGet, path: "/api/mcp-tokens", want: http.StatusForbidden},
		{name: "read-only service account tokens", principal: readOnly, method: http.MethodGet, path: "/api/service-accounts/x/tokens", want: http.StatusForbidden},
		{name: "full access post", principal: full, method: http.MethodPost, path: missions, want: http.StatusOK},
		{name: "full access mcp tokens", principal: full, method: http.MethodGet, path: "/api/mcp-tokens", want: http.StatusOK},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			req := httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, nil)
			req.Header.Set("Authorization", "Bearer tok")

			rec := httptest.NewRecorder()
			engine(tc.principal).ServeHTTP(rec, req)

			if rec.Code != tc.want {
				t.Fatalf("got %d, want %d: %s", rec.Code, tc.want, rec.Body.String())
			}

			if tc.want == http.StatusForbidden && rec.Header().Get("WWW-Authenticate") != `Bearer error="insufficient_scope"` {
				t.Errorf("WWW-Authenticate = %q", rec.Header().Get("WWW-Authenticate"))
			}
		})
	}
}

func TestAuthenticate_BackendFailure(t *testing.T) {
	t.Parallel()

	v := &fakeVerifier{err: errors.New("db down")}
	assertProblem(t, do(newEngine(v), "Bearer abc"), http.StatusServiceUnavailable)

	v = &fakeVerifier{userErr: errors.New("ldap down")}
	assertProblem(t, doCN(newEngine(v), "", "alice"), http.StatusServiceUnavailable)
}

func TestAuthenticate_ProxyHeader(t *testing.T) {
	t.Parallel()

	v := &fakeVerifier{
		principal:     domain.Principal{Subject: subjectBearer},
		userPrincipal: domain.Principal{Subject: subjectProxy},
	}

	rec := doCN(newEngine(v), "", "alice")
	if rec.Code != http.StatusOK || rec.Body.String() != subjectProxy {
		t.Fatalf("got %d %q", rec.Code, rec.Body.String())
	}

	if v.gotUsername != "alice" || v.gotToken != "" {
		t.Errorf("username %q, token %q", v.gotUsername, v.gotToken)
	}
}

func TestAuthenticate_ProxyHeaderRejected(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		cn      string
		userErr error
	}{
		"unknown user":  {"mallory", fmt.Errorf("%w: unknown", domain.ErrUnauthenticated)},
		"disabled user": {"bob", fmt.Errorf("%w: disabled", domain.ErrUnauthenticated)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			assertProblem(t, doCN(newEngine(&fakeVerifier{userErr: tc.userErr}), "", tc.cn), http.StatusUnauthorized)
		})
	}
}

func TestAuthenticate_BearerWinsOverProxyHeader(t *testing.T) {
	t.Parallel()

	v := &fakeVerifier{
		principal:     domain.Principal{Subject: subjectBearer},
		userPrincipal: domain.Principal{Subject: subjectProxy},
	}

	rec := doCN(newEngine(v), "Bearer tok", "alice")
	if rec.Code != http.StatusOK || rec.Body.String() != subjectBearer {
		t.Fatalf("got %d %q", rec.Code, rec.Body.String())
	}

	// A rejected token must not turn into the certificate's user.
	v.err = fmt.Errorf("%w: expired", domain.ErrUnauthenticated)
	assertProblem(t, doCN(newEngine(v), "Bearer tok", "alice"), http.StatusUnauthorized)

	if v.gotUsername != "" {
		t.Errorf("the certificate of %q was consulted despite the bearer token", v.gotUsername)
	}
}

func TestAuthenticate_ProxyHeaderDisabled(t *testing.T) {
	t.Parallel()

	v := &fakeVerifier{principal: domain.Principal{Subject: subjectBearer}}

	rec := doCN(newEngineWithHeader(v, ""), "Bearer tok", "alice")
	if rec.Code != http.StatusOK || rec.Body.String() != subjectBearer || v.gotUsername != "" {
		t.Fatalf("got %d %q (username %q)", rec.Code, rec.Body.String(), v.gotUsername)
	}
	// Without a bearer token the header alone must not authenticate.
	assertProblem(t, doCN(newEngineWithHeader(v, ""), "", "alice"), http.StatusUnauthorized)
}

func TestAuthenticate_ProxyHeaderFromUntrustedPeer(t *testing.T) {
	t.Parallel()

	v := &fakeVerifier{
		principal:     domain.Principal{Subject: subjectBearer},
		userPrincipal: domain.Principal{Subject: subjectProxy},
	}
	r := newEngine(v)
	send := func(authz string) *httptest.ResponseRecorder {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
		req.RemoteAddr = "203.0.113.7:4711"
		req.Header.Set(proxyHeader, "admin")

		if authz != "" {
			req.Header.Set("Authorization", authz)
		}

		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)

		return rec
	}
	// The header alone must not authenticate a direct client.
	assertProblem(t, send(""), http.StatusUnauthorized)

	if v.gotUsername != "" {
		t.Fatalf("proxy header from untrusted peer was used (username %q)", v.gotUsername)
	}
	// The bearer token is used instead.
	if rec := send("Bearer tok"); rec.Code != http.StatusOK || rec.Body.String() != subjectBearer {
		t.Fatalf("got %d %q", rec.Code, rec.Body.String())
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

	if rec := doCN(r, "", "svc-backup"); rec.Header().Get("X-Actor") != "svc-backup" {
		t.Errorf("proxy actor = %q", rec.Header().Get("X-Actor"))
	}
}
