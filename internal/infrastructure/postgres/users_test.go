package postgres_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/postgres"
)

// newPool starts a throwaway, migrated PostgreSQL container. The test is
// skipped with -short and when no Docker daemon is available.
func newPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := newEmptyPool(t)
	if err := postgres.Migrate(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	// Migrations must be idempotent.
	if err := postgres.Migrate(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	return pool
}

// newEmptyPool starts a throwaway PostgreSQL container without applying any
// migrations. The test is skipped with -short and when no Docker daemon is
// available.
func newEmptyPool(t *testing.T) *pgxpool.Pool {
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
	return pool
}

// asActor attributes writes made with the test context to actor.
func asActor(t *testing.T, actor string) context.Context {
	t.Helper()
	return domain.WithActor(t.Context(), actor)
}

// groupKeys returns the DN and name of each group, for comparisons that
// ignore generated IDs and metadata.
func groupKeys(gs []domain.Group) []string {
	keys := make([]string, 0, len(gs))
	for _, g := range gs {
		keys = append(keys, g.DN+"|"+g.Name)
	}
	return keys
}

const missingID = "0196f3a0-0000-7000-8000-0000000000ff"

func TestUserRepository(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	repo := postgres.NewUserRepository(pool)
	ctx := asActor(t, "admin")

	if _, err := repo.GetByUsername(ctx, "alice"); !errors.Is(err, domain.ErrUserNotFound) {
		t.Fatalf("empty DB: %v", err)
	}
	for _, id := range []string{missingID, "not-a-uuid"} {
		if _, err := repo.GetByID(ctx, id); !errors.Is(err, domain.ErrUserNotFound) {
			t.Fatalf("GetByID(%q) on empty DB: %v", id, err)
		}
	}
	if _, err := repo.Upsert(t.Context(), domain.User{DirectoryID: "a", Username: "alice"}); !errors.Is(err, domain.ErrNoActor) {
		t.Fatalf("Upsert without actor: %v", err)
	}

	admins := domain.Group{DN: "cn=admins,ou=groups", Name: "admins"}
	ops := domain.Group{DN: "cn=ops,ou=groups", Name: "ops"}
	alice := domain.User{DirectoryID: "a", Username: "alice", Email: "a@x", Name: "Alice", Groups: []domain.Group{ops, admins, ops}}
	aliceID, err := repo.Upsert(ctx, alice)
	if err != nil {
		t.Fatal(err)
	}
	if !isUUIDv7(aliceID) {
		t.Errorf("id %q is not a UUIDv7", aliceID)
	}
	got, err := repo.GetByUsername(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != aliceID || got.DirectoryID != "a" || got.Email != "a@x" || got.Name != "Alice" || got.Disabled ||
		!slices.Equal(groupKeys(got.Groups), []string{"cn=admins,ou=groups|admins", "cn=ops,ou=groups|ops"}) {
		t.Errorf("got %+v", got)
	}
	if got.CreatedBy != "admin" || got.UpdatedBy != "admin" || got.CreatedAt.IsZero() || !got.UpdatedAt.Equal(got.CreatedAt) {
		t.Errorf("meta after insert: %+v", got.Meta)
	}
	for _, g := range got.Groups {
		if !isUUIDv7(g.ID) || g.CreatedBy != "admin" || g.CreatedAt.IsZero() {
			t.Errorf("group %+v", g)
		}
	}
	if byID, err := repo.GetByID(ctx, aliceID); err != nil || byID.Username != "alice" || !slices.Equal(groupKeys(byID.Groups), groupKeys(got.Groups)) {
		t.Errorf("GetByID = %+v, %v", byID, err)
	}
	if _, err := repo.Upsert(ctx, domain.User{DirectoryID: "upper", Username: "Bob"}); err == nil {
		t.Error("DB must reject non-lowercase usernames")
	}

	// An identical upsert by someone else changes nothing.
	if id, err := repo.Upsert(asActor(t, "other"), alice); err != nil || id != aliceID {
		t.Fatalf("re-upsert = %q, %v", id, err)
	}
	if again, _ := repo.GetByID(ctx, aliceID); again.UpdatedBy != "admin" || !again.UpdatedAt.Equal(got.UpdatedAt) {
		t.Errorf("no-op upsert touched metadata: %+v", again.Meta)
	}

	// A second member of admins; a renamed group keeps its ID.
	renamedAdmins := domain.Group{DN: admins.DN, Name: "Administrators"}
	if _, err := repo.Upsert(ctx, domain.User{DirectoryID: "c", Username: "carol", Groups: []domain.Group{renamedAdmins}}); err != nil {
		t.Fatal(err)
	}
	after, _ := repo.GetByUsername(ctx, "alice")
	if !slices.Equal(groupKeys(after.Groups), []string{"cn=admins,ou=groups|Administrators", "cn=ops,ou=groups|ops"}) ||
		after.Groups[0].ID != got.Groups[0].ID {
		t.Errorf("after group rename: %+v", after.Groups)
	}
	if _, err := repo.Upsert(ctx, domain.User{DirectoryID: "upper-group", Username: "dave", Groups: []domain.Group{{DN: "CN=X", Name: "X"}}}); err == nil {
		t.Error("DB must reject non-lowercase group DNs")
	}

	// Update in place (nil groups are stored as empty) and leave groups.
	alice.Email, alice.Groups = "new@x", nil
	if _, err := repo.Upsert(asActor(t, "editor"), alice); err != nil {
		t.Fatal(err)
	}
	updated, _ := repo.GetByUsername(ctx, "alice")
	if updated.Email != "new@x" || len(updated.Groups) != 0 || updated.Groups == nil {
		t.Errorf("after update: %+v", updated)
	}
	if updated.CreatedBy != "admin" || !updated.CreatedAt.Equal(got.CreatedAt) || updated.UpdatedBy != "editor" || !updated.UpdatedAt.After(got.UpdatedAt) {
		t.Errorf("meta after update: %+v (before %+v)", updated.Meta, got.Meta)
	}

	// Disable and re-enable via upsert.
	if err := repo.SetDisabled(t.Context(), aliceID, true); !errors.Is(err, domain.ErrNoActor) {
		t.Errorf("SetDisabled without actor: %v", err)
	}
	if err := repo.SetDisabled(ctx, aliceID, true); err != nil {
		t.Fatal(err)
	}
	if got, _ := repo.GetByUsername(ctx, "alice"); !got.Disabled {
		t.Error("expected disabled")
	}
	if _, err := repo.Upsert(ctx, alice); err != nil {
		t.Fatal(err)
	}
	if got, _ := repo.GetByUsername(ctx, "alice"); got.Disabled {
		t.Error("upsert must re-enable")
	}
	for _, id := range []string{missingID, "missing"} {
		if err := repo.SetDisabled(ctx, id, true); !errors.Is(err, domain.ErrUserNotFound) {
			t.Errorf("SetDisabled(%q): %v", id, err)
		}
	}

	// Username takeover: a new directory entry claims "alice".
	bobID, err := repo.Upsert(ctx, domain.User{DirectoryID: "b", Username: "alice"})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := repo.GetByUsername(ctx, "alice"); got.ID != bobID {
		t.Errorf("takeover: got id %q, want %q", got.ID, bobID)
	}

	users, err := repo.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Ordered by username; "a" lost its username in the takeover and comes last.
	if len(users) != 3 || users[0].DirectoryID != "b" || users[1].DirectoryID != "c" || users[2].ID != aliceID || users[2].Username != "" ||
		!slices.Equal(groupKeys(users[1].Groups), []string{"cn=admins,ou=groups|Administrators"}) {
		t.Errorf("list: %+v", users)
	}

	// Soft-deleted users are gone for every lookup and cannot be upserted.
	if _, err := pool.Exec(ctx, `UPDATE users SET deleted_at = now() WHERE id = $1`, bobID); err == nil {
		t.Error("DB must reject a write without app.actor")
	}
	softDelete(t, pool, "users", bobID)
	if _, err := repo.GetByID(ctx, bobID); !errors.Is(err, domain.ErrUserNotFound) {
		t.Errorf("GetByID deleted: %v", err)
	}
	if _, err := repo.GetByUsername(ctx, "alice"); !errors.Is(err, domain.ErrUserNotFound) {
		t.Errorf("GetByUsername deleted: %v", err)
	}
	if users, _ := repo.List(ctx); len(users) != 2 {
		t.Errorf("List includes deleted: %+v", users)
	}
	if err := repo.SetDisabled(ctx, bobID, true); !errors.Is(err, domain.ErrUserNotFound) {
		t.Errorf("SetDisabled deleted: %v", err)
	}
	if _, err := repo.Upsert(ctx, domain.User{DirectoryID: "b", Username: "bob"}); !errors.Is(err, domain.ErrUserNotFound) {
		t.Errorf("Upsert deleted: %v", err)
	}
}

// softDelete sets deleted_at of the row with id in table, as actor "admin".
func softDelete(t *testing.T, pool *pgxpool.Pool, table, id string) {
	t.Helper()
	err := pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(t.Context(), `SELECT set_config('app.actor', 'admin', true)`); err != nil {
			return err
		}
		_, err := tx.Exec(t.Context(), `UPDATE `+pgx.Identifier{table}.Sanitize()+` SET deleted_at = now() WHERE id = $1`, id)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// isUUIDv7 reports whether id is a canonical version 7, RFC 9562 variant UUID.
func isUUIDv7(id string) bool {
	return len(id) == 36 && id[14] == '7' && strings.ContainsRune("89ab", rune(id[19]))
}
