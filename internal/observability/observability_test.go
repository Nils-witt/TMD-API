package observability_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/observability"
)

func scrape(t *testing.T, s *observability.Server) string {
	t.Helper()
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /metrics: %d", rec.Code)
	}
	return rec.Body.String()
}

func TestServerExportsMetrics(t *testing.T) {
	t.Parallel()
	reg := observability.NewRegistry()
	up := true
	if err := observability.RegisterUp(reg, "change_listener_connected", "help", func() bool { return up }); err != nil {
		t.Fatal(err)
	}
	holders := func(context.Context) (map[string]string, error) {
		return map[string]string{"workflow-engine": "me", "user-sync": "other"}, nil
	}
	if err := observability.RegisterLeases(reg, "me", []string{"workflow-engine", "user-sync"}, holders); err != nil {
		t.Fatal(err)
	}
	s := observability.NewServer("127.0.0.1:0", reg, slog.New(slog.NewTextHandler(io.Discard, nil)))

	body := scrape(t, s)
	for _, want := range []string{
		"universalgoapi_change_listener_connected 1",
		`universalgoapi_cluster_lease_held{lease="workflow-engine"} 1`,
		`universalgoapi_cluster_lease_held{lease="user-sync"} 0`,
		"universalgoapi_cluster_lease_scrape_error 0",
		"go_goroutines",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics lack %q", want)
		}
	}
	up = false
	if body := scrape(t, s); !strings.Contains(body, "universalgoapi_change_listener_connected 0") {
		t.Error("gauge does not follow the listener")
	}

	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/debug/pprof/", nil))
	if rec.Code != http.StatusOK {
		t.Errorf("pprof index: %d", rec.Code)
	}
}

func TestLeaseScrapeError(t *testing.T) {
	t.Parallel()
	reg := observability.NewRegistry()
	failing := func(context.Context) (map[string]string, error) { return nil, errors.New("redis down") }
	if err := observability.RegisterLeases(reg, "me", []string{"workflow-engine"}, failing); err != nil {
		t.Fatal(err)
	}
	body := scrape(t, observability.NewServer(":0", reg, slog.New(slog.NewTextHandler(io.Discard, nil))))
	if !strings.Contains(body, "universalgoapi_cluster_lease_scrape_error 1") || strings.Contains(body, "lease_held{") {
		t.Errorf("metrics on scrape error:\n%s", body)
	}
}

func TestRunStopsWithContext(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		observability.NewServer("127.0.0.1:0", observability.NewRegistry(), slog.New(slog.NewTextHandler(io.Discard, nil))).Run(ctx)
	}()
	cancel()
	<-done
}

func TestInboxMetrics(t *testing.T) {
	t.Parallel()
	reg := observability.NewRegistry()
	oldest := time.Now().Add(-90 * time.Second)
	var statsErr error
	if err := observability.RegisterInbox(reg, observability.InboxSources{
		Stats: func(context.Context) (domain.InboxStats, error) {
			return domain.InboxStats{Pending: 3, Claimed: 1, Failed: 2, OldestOutstanding: &oldest}, statsErr
		},
		Rows: func() (int64, int64, int64) { return 5, 2, 1 },
		Runs: func() (int64, int64) { return 7, 3 },
	}); err != nil {
		t.Fatal(err)
	}
	s := observability.NewServer("127.0.0.1:0", reg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	body := scrape(t, s)
	for _, want := range []string{
		`universalgoapi_worker_inbox_rows{status="pending"} 3`,
		`universalgoapi_worker_inbox_rows{status="failed"} 2`,
		`universalgoapi_worker_inbox_handled_total{result="completed"} 5`,
		`universalgoapi_worker_inbox_handled_total{result="claim_lost"} 1`,
		`universalgoapi_workflow_runs_total{result="failed"} 3`,
		`universalgoapi_worker_inbox_scrape_error 0`,
		`universalgoapi_worker_inbox_oldest_seconds 9`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics lack %q", want)
		}
	}
	// The inbox unreadable: the counters stay, the gauges go.
	statsErr = errors.New("down")
	body = scrape(t, s)
	if !strings.Contains(body, `universalgoapi_worker_inbox_scrape_error 1`) || strings.Contains(body, "worker_inbox_rows{") ||
		!strings.Contains(body, `universalgoapi_workflow_runs_total{result="succeeded"} 7`) {
		t.Errorf("metrics with the inbox down:\n%s", body)
	}
}
