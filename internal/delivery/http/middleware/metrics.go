package middleware

import (
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/prometheus/client_golang/prometheus"
)

// Metrics records the rate, errors and duration of the requests per route
// template (not per path, so ids do not create series) in reg.
func Metrics(reg prometheus.Registerer) (gin.HandlerFunc, error) {
	duration := prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Namespace: "universalgoapi",
		Name:      "http_request_duration_seconds",
		Help:      "Duration of HTTP requests by method, route template and status code.",
		Buckets:   []float64{.005, .01, .025, .05, .1, .25, .5, 1, 2.5, 5, 10, 30, 60},
	}, []string{"method", "route", "status"})

	inFlight := prometheus.NewGauge(prometheus.GaugeOpts{
		Namespace: "universalgoapi",
		Name:      "http_requests_in_flight",
		Help:      "HTTP requests being served.",
	})
	for _, c := range []prometheus.Collector{duration, inFlight} {
		if err := reg.Register(c); err != nil {
			return nil, err //nolint:wrapcheck // registration errors are self-explanatory
		}
	}

	return func(c *gin.Context) {
		start := time.Now()

		inFlight.Inc()
		defer inFlight.Dec()

		c.Next()

		route := c.FullPath()
		if route == "" {
			route = "unmatched"
		}

		duration.WithLabelValues(methodLabel(c.Request.Method), route, strconv.Itoa(c.Writer.Status())).
			Observe(time.Since(start).Seconds())
	}, nil
}

// knownMethods are the methods recorded as themselves. net/http accepts any
// token as a method, and the middleware runs before authentication, so
// arbitrary methods must not create series.
var knownMethods = map[string]bool{
	http.MethodGet: true, http.MethodHead: true, http.MethodPost: true,
	http.MethodPut: true, http.MethodPatch: true, http.MethodDelete: true,
	http.MethodOptions: true, http.MethodConnect: true, http.MethodTrace: true,
}

// methodLabel is the method label of method: itself if standard, else "other".
func methodLabel(method string) string {
	if knownMethods[method] {
		return method
	}

	return "other"
}
