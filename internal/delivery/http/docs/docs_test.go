package docs_test

import (
	"strings"
	"testing"

	"github.com/goccy/go-yaml"

	"github.com/nils-witt/universal-go-api/internal/delivery/http/docs"
)

func TestSpecIsValidYAML(t *testing.T) {
	t.Parallel()
	h, err := docs.New(docs.Options{
		AuthorizationURL: "https://auth.example.com/application/o/authorize/",
		TokenURL:         "https://auth.example.com/application/o/token/",
		ClientID:         "abc",
		Scopes:           []string{"openid", "profile", "email", "goauthentik.io/api"},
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
			} `yaml:"securitySchemes"`
		} `yaml:"components"`
	}
	if err := yaml.Unmarshal(h.Spec(), &spec); err != nil {
		t.Fatalf("spec is not valid YAML: %v\n%s", err, h.Spec())
	}
	if !strings.HasPrefix(spec.OpenAPI, "3.") {
		t.Errorf("openapi = %q", spec.OpenAPI)
	}
	for _, p := range []string{"/api/health", "/api/v1/whoami", "/auth/config", "/auth/me"} {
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
}
