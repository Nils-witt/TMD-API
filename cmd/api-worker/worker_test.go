package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	promtest "github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/redis/go-redis/v9"
	"github.com/testcontainers/testcontainers-go"
	tcredis "github.com/testcontainers/testcontainers-go/modules/redis"

	"nilswitt.dev/tmd-api/internal/config"
	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/infrastructure/postgres"
	"nilswitt.dev/tmd-api/internal/infrastructure/postgres/pgtest"
	"nilswitt.dev/tmd-api/internal/infrastructure/rediscluster"
	"nilswitt.dev/tmd-api/internal/observability"
	"nilswitt.dev/tmd-api/internal/testutil"
)

// newRedis starts a throwaway Redis container; skipped like pgtest.
func newRedis(t *testing.T) *redis.Client {
	t.Helper()

	if testing.Short() {
		t.Skip("skipping Redis container test in -short mode")
	}

	ctx := t.Context()

	var (
		ctr    *tcredis.RedisContainer
		runErr error
	)

	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Skipf("docker not available: %v", r)
			}
		}()

		ctr, runErr = tcredis.Run(ctx, "redis:7-alpine")
	}()

	if runErr != nil {
		if ctr == nil {
			t.Skipf("docker not available: %v", runErr)
		}

		t.Fatal(runErr)
	}

	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		_ = testcontainers.TerminateContainer(ctr, testcontainers.StopContext(ctx))
	})

	url, err := ctr.ConnectionString(ctx)
	if err != nil {
		t.Fatal(err)
	}

	client, err := rediscluster.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = client.Close() })

	return client
}

// TestWorkerRunsWorkflows runs the wired worker: a mission created through
// the API's repository is handed to it over Redis, and its workflow runs.
func TestWorkerRunsWorkflows(t *testing.T) {
	t.Parallel()

	pool := pgtest.NewPool(t)
	client := newRedis(t)
	ctx, cancel := context.WithCancel(t.Context())

	var jobs sync.WaitGroup

	t.Cleanup(func() {
		cancel()
		jobs.Wait()
		postgres.SetInboxPublisher(pool, nil)
	})

	cfg := config.WorkerConfig{
		Cluster: config.Cluster{KeyPrefix: "test:", InstanceID: "w1", LeaseTTL: 3 * time.Second},
		Inbox: config.Inbox{
			Concurrency: 2, ClaimTTL: 3 * time.Second, StaleInterval: time.Hour, StaleAge: time.Hour, FailedRetention: time.Hour,
		},
		TaskActions: config.TaskActions{WebhookTimeout: time.Second},
	}
	log := slog.New(slog.DiscardHandler)

	metrics, err := buildWorker(infra{cfg: cfg, log: log, pool: pool, redis: client, start: func(job func(context.Context)) {
		jobs.Go(func() { job(ctx) })
	}})
	if err != nil {
		t.Fatal(err)
	}

	admin := domain.WithActor(t.Context(), "admin")

	var graph domain.WorkflowGraph
	if err := json.Unmarshal([]byte(`{"nodes":[
 {"id":"trigger","kind":"mission_created","position":{"x":0,"y":0}},
 {"id":"log","kind":"add_log_entry","params":{"text":"New: {{trigger.mission.occurred_event}}"},"position":{"x":0,"y":100}}
],"edges":[{"from":"trigger","port":"next","to":"log"}]}`), &graph); err != nil {
		t.Fatal(err)
	}

	if _, err := postgres.NewWorkflowRepository(pool).Create(admin, domain.Workflow{Name: "Log new", Enabled: true, Graph: graph}); err != nil {
		t.Fatal(err)
	}

	m, err := postgres.NewMissionRepository(pool).Create(admin, domain.Mission{OccurredEvent: "Fire", Status: domain.MissionDraft, Tags: []string{}})
	if err != nil {
		t.Fatal(err)
	}

	count := func(query string, args ...any) int {
		var n int
		if err := pool.QueryRow(t.Context(), query, args...).Scan(&n); err != nil {
			t.Fatal(err)
		}

		return n
	}

	testutil.Eventually(t, 10*time.Second, "the workflow's log entry", func() bool {
		return count(`SELECT count(*) FROM log_entries WHERE mission = $1 AND text = 'New: Fire'`, m.ID) == 1
	})
	testutil.Eventually(t, 10*time.Second, "the inbox emptied", func() bool {
		return count(`SELECT count(*) FROM worker_inbox`) == 0
	})
	// The worker counts a row only after deleting it, so the empty inbox
	// alone does not mean the count is in yet.
	testutil.Eventually(t, 10*time.Second, "the row counted", func() bool {
		completed, _, _ := metrics.Rows()
		return completed == 1
	})

	// The metrics count the row and the run.
	reg := prometheus.NewRegistry()
	if err := observability.RegisterInbox(reg, metrics); err != nil {
		t.Fatal(err)
	}

	if err := promtest.GatherAndCompare(reg, strings.NewReader(`
# HELP universalgoapi_worker_inbox_handled_total Rows this worker handled, by result: completed, failed, claim_lost.
# TYPE universalgoapi_worker_inbox_handled_total counter
universalgoapi_worker_inbox_handled_total{result="claim_lost"} 0
universalgoapi_worker_inbox_handled_total{result="completed"} 1
universalgoapi_worker_inbox_handled_total{result="failed"} 0
# HELP universalgoapi_worker_inbox_rows Rows of the worker inbox by status (the same on every worker).
# TYPE universalgoapi_worker_inbox_rows gauge
universalgoapi_worker_inbox_rows{status="claimed"} 0
universalgoapi_worker_inbox_rows{status="failed"} 0
universalgoapi_worker_inbox_rows{status="pending"} 0
# HELP universalgoapi_workflow_runs_total Workflow runs of this worker, by result: succeeded, failed.
# TYPE universalgoapi_workflow_runs_total counter
universalgoapi_workflow_runs_total{result="failed"} 0
universalgoapi_workflow_runs_total{result="succeeded"} 1
`), "universalgoapi_worker_inbox_handled_total", "universalgoapi_worker_inbox_rows", "universalgoapi_workflow_runs_total"); err != nil {
		t.Error(err)
	}
}
