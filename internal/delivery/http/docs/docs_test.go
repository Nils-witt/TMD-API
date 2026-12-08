package docs_test

import (
	"strings"
	"testing"

	"github.com/goccy/go-yaml"

	"nilswitt.dev/tmd-api/internal/delivery/http/docs"
)

func TestSpecIsValidYAML(t *testing.T) {
	t.Parallel()

	h, err := docs.New(docs.Options{ //nolint:gosec // G101: OAuth endpoint URLs, not credentials
		AuthorizationURL: "https://auth.example.com/application/o/authorize/",
		TokenURL:         "https://auth.example.com/application/o/token/",
		Scopes:           []string{"openid", "profile", "email", "goauthentik.io/api"},
		ProxyAuthHeader:  "X-SSL-Client-DN",
	})
	if err != nil {
		t.Fatal(err)
	}

	var spec struct {
		OpenAPI    string         `yaml:"openapi"`
		Paths      map[string]any `yaml:"paths"`
		Components struct {
			SecuritySchemes struct {
				OAuth2 struct {
					Flows struct {
						AuthorizationCode struct {
							AuthorizationURL string            `yaml:"authorizationUrl"`
							TokenURL         string            `yaml:"tokenUrl"`
							Scopes           map[string]string `yaml:"scopes"`
						} `yaml:"authorizationCode"`
					} `yaml:"flows"`
				} `yaml:"oauth2"`
				Proxy struct {
					Type string `yaml:"type"`
					In   string `yaml:"in"`
					Name string `yaml:"name"`
				} `yaml:"proxyClientDN"`
			} `yaml:"securitySchemes"`
		} `yaml:"components"`
	}
	if err := yaml.Unmarshal(h.Spec(), &spec); err != nil {
		t.Fatalf("spec is not valid YAML: %v\n%s", err, h.Spec())
	}

	if !strings.HasPrefix(spec.OpenAPI, "3.") {
		t.Errorf("openapi = %q", spec.OpenAPI)
	}

	for _, p := range []string{
		"/health", "/ready", "/api/status", "/api/v1/whoami", "/auth/config", "/auth/me",
		"/api/v1/missions", "/api/v1/missions/{id}", "/api/v1/log-entries", "/api/v1/log-entries/{id}/revoke",
		"/api/v1/log-files/{id}/content", "/api/v1/tasks/{id}/done", "/api/v1/tasks/{id}/archive",
		"/api/v1/mission-type-groups/{id}", "/api/v1/mission-types/{id}", "/api/v1/logbook-types", "/api/v1/file-types/{id}", "/api/v1/scopes", "/api/v1/scopes/{id}",
		"/api/v1/export-templates", "/api/v1/export-templates/preview", "/api/v1/missions/{id}/intermediate-report", "/api/v1/reports", "/api/v1/reports/{id}/signed", "/api/v1/backup-status",
	} {
		if _, ok := spec.Paths[p]; !ok {
			t.Errorf("missing path %s", p)
		}
	}

	flow := spec.Components.SecuritySchemes.OAuth2.Flows.AuthorizationCode
	if flow.TokenURL != "https://auth.example.com/application/o/token/" ||
		flow.AuthorizationURL != "https://auth.example.com/application/o/authorize/" {
		t.Errorf("flow urls: %+v", flow)
	}

	if _, ok := flow.Scopes["goauthentik.io/api"]; !ok || len(flow.Scopes) != 4 {
		t.Errorf("scopes: %v", flow.Scopes)
	}

	if px := spec.Components.SecuritySchemes.Proxy; px.Type != "apiKey" || px.In != "header" || px.Name != "X-SSL-Client-DN" {
		t.Errorf("proxy scheme: %+v", px)
	}
}

func TestSpecWithoutProxyAuth(t *testing.T) {
	t.Parallel()

	h, err := docs.New(docs.Options{AuthorizationURL: "https://a/", TokenURL: "https://t/"}) //nolint:gosec // G101: OAuth endpoint URLs, not credentials
	if err != nil {
		t.Fatal(err)
	}

	var spec map[string]any
	if err := yaml.Unmarshal(h.Spec(), &spec); err != nil {
		t.Fatalf("spec is not valid YAML: %v\n%s", err, h.Spec())
	}

	if strings.Contains(string(h.Spec()), "proxyClientDN") {
		t.Error("proxy scheme must not be documented when disabled")
	}
}
