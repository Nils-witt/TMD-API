// Command api-worker runs the workflows of the worker inbox: the API writes an
// inbox row for every change that may start workflows and hands its id over
// Redis; the workers claim, run and delete the rows (see
// usecase.InboxWorker). Any number of workers may run side by side. The API
// owns the database schema: the worker only verifies it.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"nilswitt.dev/tmd-kit/buildinfo"
	"nilswitt.dev/tmd-kit/configlog"
	"nilswitt.dev/tmd-kit/health"
	"nilswitt.dev/tmd-kit/logging"

	"nilswitt.dev/tmd-api/internal/config"
	"nilswitt.dev/tmd-api/internal/infrastructure/postgres"
	"nilswitt.dev/tmd-api/internal/infrastructure/rediscluster"
	"nilswitt.dev/tmd-api/internal/observability"
)

// shutdownTimeout bounds stopping the health listener.
const shutdownTimeout = 5 * time.Second

// configUnset describes in the startup log what an unset variable without a
// default stands for.
var configUnset = map[string]string{
	"METRICS_ADDR": "metrics off",
	"INSTANCE_ID":  "host name and a random suffix",
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == health.CommandName {
		os.Exit(health.Command(os.Stderr, "WORKER_HTTP_ADDR", ":8081"))
	}

	if err := run(); err != nil {
		slog.Error("worker stopped", "error", err)
		os.Exit(1)
	}
}

// run starts the worker and blocks until it has stopped. Shutdown waits for
// the rows being handled.
func run() error {
	cfg, err := config.LoadWorker(".env")
	if err != nil {
		return err
	}

	log := logging.New(os.Stdout, cfg.Log)
	slog.SetDefault(log)

	build := buildinfo.Get()
	log.Info("starting worker", "version", build.Version, "commit", build.Commit, "build_time", build.BuildTime,
		"instance", cfg.Cluster.InstanceID)
	configlog.Log[config.WorkerConfig](log, configUnset)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := openDatabase(ctx, cfg.Database.URL)
	if err != nil {
		return err
	}

	defer pool.Close()

	redisClient, err := rediscluster.Open(ctx, cfg.Cluster.RedisURL)
	if err != nil {
		return err
	}
	defer func() { _ = redisClient.Close() }()

	// The jobs run until the signal, then are awaited before Redis and the
	// pool close (deferred above, so they run after this).
	var background sync.WaitGroup
	defer background.Wait()

	start := func(job func(context.Context)) { background.Go(func() { job(ctx) }) }

	metrics, err := buildWorker(infra{cfg: cfg, log: log, pool: pool, redis: redisClient, start: start})
	if err != nil {
		return err
	}

	if cfg.MetricsAddr != "" {
		reg := observability.NewRegistry()
		if err := observability.RegisterPool(reg, pool); err != nil {
			return err
		}

		if err := observability.RegisterInbox(reg, metrics); err != nil {
			return err
		}

		start(observability.NewServer(cfg.MetricsAddr, reg, log).Run)
	}

	return serveHealth(ctx, cfg.HTTPAddr, pool, log)
}

// openDatabase connects to PostgreSQL and verifies the schema, which the
// API migrates: a worker of another version refuses to start.
func openDatabase(ctx context.Context, url string) (*pgxpool.Pool, error) {
	pool, err := postgres.Open(ctx, url)
	if err != nil {
		return nil, err
	}

	if err := postgres.Verify(ctx, pool); err != nil {
		pool.Close()
		return nil, err
	}

	return pool, nil
}

// serveHealth answers GET /health on addr until ctx is done: 200 while the
// database answers.
func serveHealth(ctx context.Context, addr string, pool *pgxpool.Pool, log *slog.Logger) error {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, r *http.Request) {
		if err := pool.Ping(r.Context()); err != nil {
			http.Error(w, "database: "+err.Error(), http.StatusServiceUnavailable)
			return
		}

		w.WriteHeader(http.StatusOK)
	})
	srv := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	errCh := make(chan error, 1)

	go func() {
		log.Info("worker health listening", "addr", addr)

		errCh <- srv.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			return fmt.Errorf("health listener: %w", err)
		}

		return nil
	case <-ctx.Done():
	}

	log.Info("stopping worker")

	shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("stopping the health listener: %w", err)
	}

	return nil
}
