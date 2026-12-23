package observability_test

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"nilswitt.dev/tmd-kit/replica"

	"nilswitt.dev/tmd-api/internal/observability"
)

func TestReplicaMetrics(t *testing.T) {
	t.Parallel()

	var (
		reg    = observability.NewRegistry()
		caches = &observability.ReplicaCaches{}
		st     = replica.Status{Epoch: "e2", Position: 10, SyncedAt: time.Unix(1000, 0)}
		err    error
	)

	if err := observability.RegisterReplica(reg, func(context.Context) (replica.Status, error) { return st, err }, caches); err != nil {
		t.Fatal(err)
	}

	s := observability.NewServer("127.0.0.1:0", reg, slog.New(slog.DiscardHandler))

	caches.Seen(t.Context(), "behind", "e2", 3)
	caches.Seen(t.Context(), "behind", "e2", 7)
	caches.Seen(t.Context(), "old", "e1", 99)

	body := scrape(t, s)
	for _, want := range []string{
		"tmd_api_replica_position 10",
		"tmd_api_replica_synced_timestamp_seconds 1000",
		"tmd_api_replica_scrape_error 0",
		`tmd_api_replica_cache_lag_batches{server_id="behind"} 3`,
		`tmd_api_replica_cache_lag_batches{server_id="old"} 10`,
		`tmd_api_replica_cache_last_request_timestamp_seconds{server_id="old"} `,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("metrics lack %q", want)
		}
	}

	err = errors.New("database down")

	if body := scrape(t, s); !strings.Contains(body, "tmd_api_replica_scrape_error 1") {
		t.Error("a failed read is not reported")
	}
}

func TestReplicaCaches_Nil(t *testing.T) {
	t.Parallel()

	var caches *observability.ReplicaCaches

	caches.Seen(t.Context(), "a", "e1", 1) // Without METRICS_ADDR.
}
