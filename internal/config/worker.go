package config

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/caarlos0/env/v11"
	"github.com/joho/godotenv"

	"nilswitt.dev/tmd-kit/logging"
)

// WorkerConfig is the configuration of the worker (cmd/api-worker), which runs
// the workflows of the worker inbox. It shares the database, Redis, units
// server and task action settings with the API.
type WorkerConfig struct {
	// HTTPAddr serves the worker's health (GET /health) and, if metrics
	// are on, nothing else: metrics go to MetricsAddr.
	HTTPAddr    string `env:"WORKER_HTTP_ADDR" envDefault:":8081"`
	MetricsAddr string `env:"METRICS_ADDR"`
	// Log is LOG_LEVEL and LOG_FORMAT.
	Log logging.Config

	Database    Database
	Cluster     Cluster
	Units       Units
	TaskActions TaskActions
	Inbox       Inbox
}

// Inbox configures how the worker handles the worker inbox.
type Inbox struct {
	// Concurrency is how many rows a worker handles at once.
	Concurrency int `env:"WORKER_CONCURRENCY" envDefault:"4"`
	// ClaimTTL is how long a row stays claimed by a worker that stopped
	// renewing it before another takes it over.
	ClaimTTL time.Duration `env:"WORKER_CLAIM_TTL" envDefault:"60s"`
	// StaleInterval is how often the worker scans for rows not handed to
	// it, pending for StaleAge at least.
	StaleInterval time.Duration `env:"WORKER_STALE_INTERVAL" envDefault:"30s"`
	StaleAge      time.Duration `env:"WORKER_STALE_AGE" envDefault:"30s"`
	// FailedRetention is how long failed rows are kept.
	FailedRetention time.Duration `env:"WORKER_FAILED_RETENTION" envDefault:"168h"`
}

// LoadWorker reads the worker's configuration like Load.
func LoadWorker(envFile string) (WorkerConfig, error) {
	if envFile != "" {
		if err := godotenv.Load(envFile); err != nil && !errors.Is(err, os.ErrNotExist) {
			return WorkerConfig{}, fmt.Errorf("loading %s: %w", envFile, err)
		}
	}

	cfg, err := env.ParseAs[WorkerConfig]()
	if err != nil {
		return WorkerConfig{}, fmt.Errorf("parsing environment: %w", err)
	}

	cfg.HTTPAddr = strings.TrimSpace(cfg.HTTPAddr)
	if err := trimUnits(&cfg.Units); err != nil {
		return WorkerConfig{}, err
	}

	if err := validateCluster(&cfg.Cluster, true); err != nil {
		return WorkerConfig{}, err
	}

	in := cfg.Inbox
	switch {
	case in.Concurrency <= 0:
		return WorkerConfig{}, errors.New("WORKER_CONCURRENCY must be positive")
	case in.ClaimTTL < 3*time.Second:
		return WorkerConfig{}, errors.New("WORKER_CLAIM_TTL must be at least 3s")
	case in.StaleInterval <= 0 || in.StaleAge <= 0 || in.FailedRetention <= 0:
		return WorkerConfig{}, errors.New("WORKER_STALE_INTERVAL, WORKER_STALE_AGE and WORKER_FAILED_RETENTION must be positive")
	case cfg.TaskActions.WebhookTimeout <= 0:
		return WorkerConfig{}, errors.New("TASK_WEBHOOK_TIMEOUT must be positive")
	}

	return cfg, nil
}
