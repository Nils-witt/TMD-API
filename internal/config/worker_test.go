package config_test

import (
	"os"
	"testing"
	"time"

	"github.com/nils-witt/universal-go-api/internal/config"
)

func clearWorkerEnv(t *testing.T) {
	t.Helper()
	clearEnv(t)

	for _, k := range []string{
		"WORKER_HTTP_ADDR", "METRICS_ADDR", "WORKER_CONCURRENCY", "WORKER_CLAIM_TTL", "WORKER_STALE_INTERVAL",
		"WORKER_STALE_AGE", "WORKER_FAILED_RETENTION", "TASK_WEBHOOK_TIMEOUT",
	} {
		t.Setenv(k, "")

		if err := os.Unsetenv(k); err != nil {
			t.Fatal(err)
		}
	}
}

func TestLoadWorker(t *testing.T) {
	clearWorkerEnv(t)
	t.Setenv("DATABASE_URL", "postgres://u:p@localhost:5432/app")
	t.Setenv(envRedisURL, "redis://localhost:6379/0")

	cfg, err := config.LoadWorker("")
	if err != nil {
		t.Fatal(err)
	}

	in := cfg.Inbox
	if cfg.HTTPAddr != ":8081" || in.Concurrency != 4 || in.ClaimTTL != time.Minute || in.StaleInterval != 30*time.Second ||
		in.StaleAge != 30*time.Second || in.FailedRetention != 7*24*time.Hour || cfg.Cluster.InstanceID == "" {
		t.Errorf("defaults %+v", cfg)
	}

	for name, env := range map[string][2]string{
		"concurrency": {"WORKER_CONCURRENCY", "0"},
		"claim ttl":   {"WORKER_CLAIM_TTL", "1s"},
		"retention":   {"WORKER_FAILED_RETENTION", "0s"},
		"redis":       {envRedisURL, "http://x"},
		"units":       {"UNITS_URL", "https://units"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(env[0], env[1])

			if _, err := config.LoadWorker(""); err == nil {
				t.Errorf("%s=%s accepted", env[0], env[1])
			}
		})
	}
}

//nolint:paralleltest // clearWorkerEnv changes the process environment with t.Setenv.
func TestLoadWorker_Required(t *testing.T) {
	clearWorkerEnv(t)

	if _, err := config.LoadWorker(""); err == nil {
		t.Error("loaded without DATABASE_URL and REDIS_URL")
	}
}
