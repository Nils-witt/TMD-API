package handler

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/delivery/http/problem"
)

// readyCheckTimeout bounds each readiness check.
const readyCheckTimeout = 2 * time.Second

// ReadyResponse is returned by GET /api/ready when the instance is ready.
type ReadyResponse struct {
	Status   string `json:"status"`
	Instance string `json:"instance,omitempty"`
}

// ReadinessCheck is one dependency the instance needs to serve requests.
type ReadinessCheck struct {
	Name  string
	Check func(ctx context.Context) error
}

// Readiness serves GET /api/ready: whether a load balancer should send this
// instance requests. It is not while draining before shutdown or while a
// check fails.
type Readiness struct {
	instance string
	checks   []ReadinessCheck
	draining atomic.Bool
}

// NewReadiness returns a Readiness for the instance instance running checks.
func NewReadiness(instance string, checks ...ReadinessCheck) *Readiness {
	return &Readiness{instance: instance, checks: checks}
}

// Drain makes the instance answer not ready from now on.
func (r *Readiness) Drain() { r.draining.Store(true) }

// Serve answers 200 when ready, else 503 naming what is not.
func (r *Readiness) Serve(c *gin.Context) {
	if r.draining.Load() {
		problem.Write(c, http.StatusServiceUnavailable, "shutting down")
		return
	}
	var failed []string
	for _, ch := range r.checks {
		ctx, cancel := context.WithTimeout(c.Request.Context(), readyCheckTimeout)
		err := ch.Check(ctx)
		cancel()
		if err != nil {
			failed = append(failed, ch.Name)
		}
	}
	if len(failed) > 0 {
		problem.Write(c, http.StatusServiceUnavailable, "not ready: "+strings.Join(failed, ", "))
		return
	}
	c.JSON(http.StatusOK, ReadyResponse{Status: "ready", Instance: r.instance})
}
