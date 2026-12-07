package http_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"nilswitt.dev/tmd-kit/health"

	httpdelivery "nilswitt.dev/tmd-api/internal/delivery/http"
	"nilswitt.dev/tmd-api/internal/usecase"
)

type fakeCluster struct{}

func (fakeCluster) Status(context.Context) (usecase.ClusterStatus, error) {
	at := time.Date(2026, 11, 11, 10, 0, 0, 0, time.UTC)

	return usecase.ClusterStatus{
		Self:      "api-1",
		Instances: []usecase.InstanceInfo{{ID: "api-1", Version: "v1", StartedAt: at, LastSeen: at}},
		Leases:    map[string]string{usecase.LeaseWorkflowDue: "api-1"},
	}, nil
}

func TestReady(t *testing.T) {
	t.Parallel()

	var redisErr error

	ready := health.NewReadiness("api-1",
		health.Check{Name: "database", Check: func(context.Context) error { return nil }},
		health.Check{Name: "redis", Check: func(context.Context) error { return redisErr }},
	)
	env := newEnvWithAdminGroup(t, adminGroup, func(d *httpdelivery.Deps) { d.Ready = ready })

	for _, path := range []string{"/ready", "/api/ready"} {
		if rec := env.get(path, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"instance":"api-1"`) {
			t.Fatalf("%s: %d %s", path, rec.Code, rec.Body)
		}
	}

	redisErr = errors.New("down")

	if rec := env.get("/api/ready", ""); rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "not ready: redis") {
		t.Fatalf("redis down: %d %s", rec.Code, rec.Body)
	}

	redisErr = nil

	ready.Drain()

	if rec := env.get("/api/ready", ""); rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "shutting down") {
		t.Fatalf("draining: %d %s", rec.Code, rec.Body)
	}
	// Liveness stays up while draining.
	for _, path := range []string{"/health", "/api/health"} {
		if rec := env.get(path, ""); rec.Code != http.StatusOK {
			t.Fatalf("%s while draining: %d", path, rec.Code)
		}
	}
}

func TestClusterStatus(t *testing.T) {
	t.Parallel()
	env := newEnvWithAdminGroup(t, adminGroup, func(d *httpdelivery.Deps) { d.Cluster = fakeCluster{} })
	admin := env.provider.Token(t, env.provider.Claims())

	rec := env.get("/api/v1/cluster", admin)

	want := `{"self":"api-1","instances":[{"id":"api-1","hostname":"","version":"v1",` +
		`"started_at":"2026-11-11T10:00:00Z","last_seen":"2026-11-11T10:00:00Z"}],"leases":{"workflow-due":"api-1"}}`
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != want {
		t.Fatalf("cluster: %d\n got %s\nwant %s", rec.Code, rec.Body, want)
	}

	if rec := env.get("/api/v1/cluster", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated: %d", rec.Code)
	}

	other := newEnvWithAdminGroup(t, "other-admins", func(d *httpdelivery.Deps) { d.Cluster = fakeCluster{} })
	if rec := other.get("/api/v1/cluster", other.provider.Token(t, other.provider.Claims())); rec.Code != http.StatusForbidden {
		t.Fatalf("non-admin: %d %s", rec.Code, rec.Body)
	}
}
