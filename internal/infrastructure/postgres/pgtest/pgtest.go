// Package pgtest starts throwaway PostgreSQL containers for tests.
package pgtest

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/nils-witt/universal-go-api/internal/infrastructure/postgres"
)

// NewPool starts a throwaway PostgreSQL container with all migrations
// applied. The test is skipped with -short and when no Docker daemon is
// available.
func NewPool(t *testing.T) *pgxpool.Pool {
	t.Helper()

	pool := NewEmptyPool(t)
	if err := postgres.Migrate(t.Context(), pool); err != nil {
		t.Fatal(err)
	}

	return pool
}

// NewEmptyPool starts a throwaway PostgreSQL container without applying any
// migrations. The test is skipped with -short and when no Docker daemon is
// available.
func NewEmptyPool(t *testing.T) *pgxpool.Pool {
	t.Helper()

	if testing.Short() {
		t.Skip("skipping PostgreSQL container test in -short mode")
	}

	ctx := t.Context()

	var (
		ctr    *tcpostgres.PostgresContainer
		runErr error
	)

	func() {
		defer func() {
			// testcontainers panics when no Docker provider can be found.
			if r := recover(); r != nil {
				t.Skipf("docker not available: %v", r)
			}
		}()

		ctr, runErr = tcpostgres.Run(ctx, "postgres:17-alpine",
			tcpostgres.WithDatabase("app"), tcpostgres.WithUsername("app"), tcpostgres.WithPassword("app"),
			tcpostgres.BasicWaitStrategies(),
		)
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

	url, err := ctr.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}

	pool, err := postgres.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(pool.Close)

	return pool
}
