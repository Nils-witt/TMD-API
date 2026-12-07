package middleware_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/nils-witt/universal-go-api/internal/delivery/http/middleware"
)

func TestMetrics_RecordsRouteTemplate(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)

	reg := prometheus.NewRegistry()

	m, err := middleware.Metrics(reg)
	if err != nil {
		t.Fatal(err)
	}

	r := gin.New()
	r.Use(m)
	r.GET("/items/:id", func(c *gin.Context) { c.Status(http.StatusNoContent) })

	for _, path := range []string{"/items/1", "/items/2", "/nope"} {
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, nil))
	}

	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}

	counts := map[string]uint64{}

	for _, f := range families {
		if f.GetName() != "universalgoapi_http_request_duration_seconds" {
			continue
		}

		for _, metric := range f.GetMetric() {
			labels := map[string]string{}
			for _, l := range metric.GetLabel() {
				labels[l.GetName()] = l.GetValue()
			}

			counts[labels["route"]+" "+labels["status"]] += metric.GetHistogram().GetSampleCount()
		}
	}

	if counts["/items/:id 204"] != 2 || counts["unmatched 404"] != 1 || len(counts) != 2 {
		t.Errorf("recorded %v", counts)
	}

	if _, err := middleware.Metrics(reg); err == nil {
		t.Error("registering twice should fail")
	}
}

// Requests reach the middleware before authentication, so non-standard
// methods must share one series instead of creating one each.
func TestMetrics_BoundsMethodLabel(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)

	reg := prometheus.NewRegistry()

	m, err := middleware.Metrics(reg)
	if err != nil {
		t.Fatal(err)
	}

	r := gin.New()
	r.Use(m)

	for _, method := range []string{http.MethodGet, "FOO", "BAR", "X-LONGMETHODTOKEN"} {
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequestWithContext(t.Context(), method, "/nope", nil))
	}

	families, err := reg.Gather()
	if err != nil {
		t.Fatal(err)
	}

	methods := map[string]uint64{}

	for _, f := range families {
		if f.GetName() != "universalgoapi_http_request_duration_seconds" {
			continue
		}

		for _, metric := range f.GetMetric() {
			for _, l := range metric.GetLabel() {
				if l.GetName() == "method" {
					methods[l.GetValue()] += metric.GetHistogram().GetSampleCount()
				}
			}
		}
	}

	if methods[http.MethodGet] != 1 || methods["other"] != 3 || len(methods) != 2 {
		t.Errorf("method labels %v, want GET:1 other:3", methods)
	}
}
