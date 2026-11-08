package postgres_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/postgres"
)

// newRepo starts a throwaway PostgreSQL container. The test is skipped with
// -short and when no Docker daemon is available.
func newRepo(t *testing.T) *postgres.UserRepository {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping PostgreSQL container test in -short mode")
	}
	ctx := t.Context()
	var ctr *tcpostgres.PostgresContainer
	var runErr error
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
	if err := postgres.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	// Migrations must be idempotent.
	if err := postgres.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	return postgres.NewUserRepository(pool)
}

func TestUserRepository(t *testing.T) {
	t.Parallel()
	repo := newRepo(t)
	ctx := t.Context()

	if _, err := repo.GetByUsername(ctx, "alice"); !errors.Is(err, domain.ErrUserNotFound) {
		t.Fatalf("empty DB: %v", err)
	}

	alice := domain.User{ID: "a", Username: "alice", Email: "a@x", Name: "Alice", Groups: []string{"admins"}}
	if err := repo.Upsert(ctx, alice); err != nil {
		t.Fatal(err)
	}
	got, err := repo.GetByUsername(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != "a" || got.Email != "a@x" || got.Name != "Alice" || !slices.Equal(got.Groups, []string{"admins"}) || got.Disabled {
		t.Errorf("got %+v", got)
	}
	if err := repo.Upsert(ctx, domain.User{ID: "upper", Username: "Bob"}); err == nil {
		t.Error("DB must reject non-lowercase usernames")
	}

	// Update in place (nil groups are stored as empty).
	alice.Email, alice.Groups = "new@x", nil
	if err := repo.Upsert(ctx, alice); err != nil {
		t.Fatal(err)
	}
	if got, _ := repo.GetByUsername(ctx, "alice"); got.Email != "new@x" || len(got.Groups) != 0 || got.Groups == nil {
		t.Errorf("after update: %+v", got)
	}

	// Disable and re-enable via upsert.
	if err := repo.SetDisabled(ctx, "a", true); err != nil {
		t.Fatal(err)
	}
	if got, _ := repo.GetByUsername(ctx, "alice"); !got.Disabled {
		t.Error("expected disabled")
	}
	if err := repo.Upsert(ctx, alice); err != nil {
		t.Fatal(err)
	}
	if got, _ := repo.GetByUsername(ctx, "alice"); got.Disabled {
		t.Error("upsert must re-enable")
	}
	if err := repo.SetDisabled(ctx, "missing", true); !errors.Is(err, domain.ErrUserNotFound) {
		t.Errorf("SetDisabled unknown id: %v", err)
	}

	// Username takeover: a new directory entry claims "alice".
	if err := repo.Upsert(ctx, domain.User{ID: "b", Username: "alice"}); err != nil {
		t.Fatal(err)
	}
	if got, _ := repo.GetByUsername(ctx, "alice"); got.ID != "b" {
		t.Errorf("takeover: got id %q", got.ID)
	}

	users, err := repo.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(users) != 2 || users[0].ID != "a" || users[0].Username != "" || users[1].ID != "b" {
		t.Errorf("list: %+v", users)
	}
}
