package http_test

import (
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/goccy/go-yaml"

	"nilswitt.dev/tmd-kit/logout"

	httpdelivery "nilswitt.dev/tmd-api/internal/delivery/http"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// pathParamRE matches gin path parameters (":id").
var pathParamRE = regexp.MustCompile(`:([a-z_]+)`)

// TestSpecMatchesRouter checks that every route is documented in the OpenAPI
// spec with its method, and that every documented operation is routed.
func TestSpecMatchesRouter(t *testing.T) {
	t.Parallel()

	var spec []byte

	env := newEnvWithUsers(t, adminGroup, newMemRepo(), func(d *httpdelivery.Deps) {
		// Turn on the optional routes, so all documented ones exist.
		d.Cluster = usecase.NewClusterService("test", nil, nil)
		d.BackupInstances = usecase.NewBackupInstanceService(nil)
		withTokenPool(t, nil)(d)
		d.Logouts = logout.New(logout.Deps{})
		d.OfflinePass = newPassIssuer(t)
		d.Screens = usecase.NewScreenService(usecase.ScreenDeps{})
		d.ScreenKey = http.NotFoundHandler()
		spec = d.Docs.Spec()
	})

	var doc struct {
		Paths map[string]map[string]any `yaml:"paths"`
	}
	if err := yaml.Unmarshal(spec, &doc); err != nil {
		t.Fatal(err)
	}

	documented := map[string]bool{}

	for path, item := range doc.Paths {
		for method := range item {
			if slices.Contains([]string{"get", "put", "post", "patch", "delete"}, method) {
				documented[strings.ToUpper(method)+" "+path] = true
			}
		}
	}

	routed := map[string]bool{}

	for _, r := range env.router.Routes() {
		if strings.HasPrefix(r.Path, "/docs") || r.Method == http.MethodHead {
			continue // the docs themselves
		}

		routed[r.Method+" "+pathParamRE.ReplaceAllString(r.Path, "{$1}")] = true
	}

	// Guards against a vacuous pass (e.g. the spec failing to parse paths).
	if len(routed) < 100 || len(documented) < 100 {
		t.Fatalf("only %d routes and %d documented operations", len(routed), len(documented))
	}

	for op := range routed {
		if !documented[op] {
			t.Errorf("route %s is not documented in openapi.yaml.tmpl", op)
		}
	}

	for op := range documented {
		if !routed[op] {
			t.Errorf("documented operation %s has no route", op)
		}
	}
}
