package http_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	httpdelivery "github.com/nils-witt/universal-go-api/internal/delivery/http"
	"github.com/nils-witt/universal-go-api/internal/delivery/http/docs"
	"github.com/nils-witt/universal-go-api/internal/delivery/http/handler"
	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/oidc"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/oidc/oidctest"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

const clientID = "spa-client"

type testEnv struct {
	router   *gin.Engine
	provider *oidctest.Provider
}

func newEnv(t *testing.T) testEnv {
	t.Helper()
	gin.SetMode(gin.TestMode)
	p := oidctest.New(t, clientID)
	v, err := oidc.NewVerifier(t.Context(), oidc.Options{Issuer: p.Issuer(), Audience: clientID})
	if err != nil {
		t.Fatal(err)
	}
	ep := v.Endpoints()
	d, err := docs.New(docs.Options{
		AuthorizationURL: ep.AuthorizationEndpoint, TokenURL: ep.TokenEndpoint,
		ClientID: clientID, Scopes: []string{"openid", "profile", "email"},
	})
	if err != nil {
		t.Fatal(err)
	}
	r, err := httpdelivery.NewRouter(httpdelivery.Deps{
		Logger:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		Verifier: v,
		Identity: usecase.NewIdentityService(),
		AuthConfig: handler.AuthConfig{
			Issuer: ep.Issuer, ClientID: clientID, Audience: clientID,
			Scopes:                []string{"openid", "profile", "email"},
			AuthorizationEndpoint: ep.AuthorizationEndpoint, TokenEndpoint: ep.TokenEndpoint,
		},
		Docs:           d,
		AllowedOrigins: []string{"https://spa.example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return testEnv{router: r, provider: p}
}

func (e testEnv) get(path, token string, headers ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	return rec
}

func TestRoutes(t *testing.T) {
	t.Parallel()
	env := newEnv(t)
	token := env.provider.Token(t, env.provider.Claims())

	tests := []struct {
		name     string
		path     string
		token    string
		status   int
		contains string
	}{
		{"health", "/api/health", "", 200, `"status":"ok"`},
		{"whoami unauthenticated", "/api/v1/whoami", "", 401, `"status":401`},
		{"whoami invalid token", "/api/v1/whoami", "garbage", 401, `invalid or expired`},
		{"whoami", "/api/v1/whoami", token, 200, `"username":"jdoe"`},
		{"auth config", "/auth/config", "", 200, `"client_id":"spa-client"`},
		{"auth me unauthenticated", "/auth/me", "", 401, ""},
		{"auth me", "/auth/me", token, 200, `"preferred_username":"jdoe"`},
		{"docs index", "/docs/", "", 200, `swagger-ui-bundle.js`},
		{"docs spec", "/docs/openapi.yaml", "", 200, `tokenUrl: "` + env.provider.Issuer() + `token/"`},
		{"docs initializer", "/docs/swagger-initializer.js", "", 200, `"clientId":"spa-client"`},
		{"docs asset", "/docs/swagger-ui.css", "", 200, ""},
		{"docs redirect page", "/docs/oauth2-redirect.html", "", 200, "oauth2-redirect.js"},
		{"docs hidden file", "/docs/VERSION", "", 404, ""},
		{"docs traversal", "/docs/../../go.mod", "", 404, ""},
		{"not found", "/nope", "", 404, `"status":404`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			rec := env.get(tc.path, tc.token)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d; body: %s", rec.Code, tc.status, rec.Body)
			}
			if tc.contains != "" && !strings.Contains(rec.Body.String(), tc.contains) {
				t.Errorf("body does not contain %q:\n%s", tc.contains, rec.Body)
			}
			if rec.Header().Get("X-Request-ID") == "" {
				t.Error("missing X-Request-ID")
			}
		})
	}
}

func TestWhoAmIResponse(t *testing.T) {
	t.Parallel()
	env := newEnv(t)
	rec := env.get("/api/v1/whoami", env.provider.Token(t, env.provider.Claims()))
	var p domain.Principal
	if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
		t.Fatal(err)
	}
	if p.Subject != "user-123" || len(p.Groups) != 2 {
		t.Errorf("unexpected principal %+v", p)
	}
}

func TestDocsRedirect(t *testing.T) {
	t.Parallel()
	rec := newEnv(t).get("/docs", "")
	if rec.Code != http.StatusMovedPermanently || rec.Header().Get("Location") != "/docs/" {
		t.Errorf("got %d → %q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestCORS(t *testing.T) {
	t.Parallel()
	env := newEnv(t)

	rec := env.get("/api/health", "", "Origin", "https://spa.example.com")
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "https://spa.example.com" {
		t.Errorf("allowed origin: ACAO = %q", got)
	}

	rec = env.get("/api/health", "", "Origin", "https://evil.example.com")
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("disallowed origin: ACAO = %q", got)
	}

	req := httptest.NewRequest(http.MethodOptions, "/api/v1/whoami", nil)
	req.Header.Set("Origin", "https://spa.example.com")
	req.Header.Set("Access-Control-Request-Method", "GET")
	req.Header.Set("Access-Control-Request-Headers", "authorization")
	pre := httptest.NewRecorder()
	env.router.ServeHTTP(pre, req)
	if pre.Code != http.StatusNoContent || !strings.Contains(strings.ToLower(pre.Header().Get("Access-Control-Allow-Headers")), "authorization") {
		t.Errorf("preflight: %d %v", pre.Code, pre.Header())
	}
}
