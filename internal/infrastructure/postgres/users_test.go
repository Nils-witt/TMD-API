package postgres_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/infrastructure/postgres"
	"nilswitt.dev/tmd-api/internal/infrastructure/postgres/pgtest"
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
	return pgtest.NewEmptyPool(t)
}

// asActor attributes writes made with the test context to actor, holding
// every mission and unit permission (no session: every scope).
func asActor(t *testing.T, actor string) context.Context {
	t.Helper()

	return domain.WithPermissions(domain.WithActor(t.Context(), actor),
		domain.NewPermissionSet(domain.PermissionMissionsManage, domain.PermissionUnitsManage))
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

// TestUserRepository walks through the life of synced users as one
// scenario: each subtest builds on the state the ones before left.
//
//nolint:paralleltest // subtests build on each other's state and run in order.
func TestUserRepository(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	repo := postgres.NewUserRepository(pool)
	ctx := asActor(t, userAdmin)
	// noActor is ctx without an acting user, which writes need.
	noActor := domain.WithActor(ctx, "")
	admins := domain.Group{DN: "cn=admins,ou=groups", Name: groupAdmins}
	ops := domain.Group{DN: "cn=ops,ou=groups", Name: "ops"}
	alice := domain.User{DirectoryID: "a", Username: userAlice, Email: emailA, Name: "Alice", Groups: []domain.Group{ops, admins, ops}}
	// The users the subtests share, and alice as first stored.
	var (
		aliceID, bobID string
		stored         domain.User
	)

	t.Run("an empty database has no users and writes need an actor", func(t *testing.T) {
		if _, err := repo.GetByUsername(ctx, userAlice); !errors.Is(err, domain.ErrUserNotFound) {
			t.Fatalf("empty DB: %v", err)
		}

		for _, id := range []string{missingID, "not-a-uuid"} {
			if _, err := repo.GetByID(ctx, id); !errors.Is(err, domain.ErrUserNotFound) {
				t.Fatalf("GetByID(%q) on empty DB: %v", id, err)
			}
		}

		if _, err := repo.Upsert(noActor, domain.User{DirectoryID: "a", Username: userAlice}); !errors.Is(err, domain.ErrNoActor) {
			t.Fatalf("Upsert without actor: %v", err)
		}
	})

	t.Run("an upsert stores the user with its groups and metadata", func(t *testing.T) {
		var err error
		if aliceID, err = repo.Upsert(ctx, alice); err != nil {
			t.Fatal(err)
		}

		if !isUUIDv7(aliceID) {
			t.Errorf("id %q is not a UUIDv7", aliceID)
		}

		if stored, err = repo.GetByUsername(ctx, userAlice); err != nil {
			t.Fatal(err)
		}

		if stored.ID != aliceID || stored.DirectoryID != "a" || stored.Email != emailA || stored.Name != "Alice" || stored.Disabled ||
			!slices.Equal(groupKeys(stored.Groups), []string{"cn=admins,ou=groups|admins", "cn=ops,ou=groups|ops"}) {
			t.Errorf("got %+v", stored)
		}

		if stored.CreatedBy != userAdmin || stored.UpdatedBy != userAdmin || stored.CreatedAt.IsZero() || !stored.UpdatedAt.Equal(stored.CreatedAt) {
			t.Errorf("meta after insert: %+v", stored.Meta)
		}

		for _, g := range stored.Groups {
			if !isUUIDv7(g.ID) || g.CreatedBy != userAdmin || g.CreatedAt.IsZero() {
				t.Errorf("group %+v", g)
			}
		}

		if byID, err := repo.GetByID(ctx, aliceID); err != nil || byID.Username != userAlice || !slices.Equal(groupKeys(byID.Groups), groupKeys(stored.Groups)) {
			t.Errorf("GetByID = %+v, %v", byID, err)
		}

		if _, err := repo.Upsert(ctx, domain.User{DirectoryID: "upper", Username: nameBob}); err == nil {
			t.Error("DB must reject non-lowercase usernames")
		}
	})

	t.Run("an identical upsert by someone else changes nothing", func(t *testing.T) {
		if id, err := repo.Upsert(domain.WithActor(ctx, "other"), alice); err != nil || id != aliceID {
			t.Fatalf("re-upsert = %q, %v", id, err)
		}

		if again, _ := repo.GetByID(ctx, aliceID); again.UpdatedBy != userAdmin || !again.UpdatedAt.Equal(stored.UpdatedAt) {
			t.Errorf("no-op upsert touched metadata: %+v", again.Meta)
		}
	})

	t.Run("a renamed group keeps its id", func(t *testing.T) {
		renamedAdmins := domain.Group{DN: admins.DN, Name: "Administrators"}
		if _, err := repo.Upsert(ctx, domain.User{DirectoryID: "c", Username: userCarol, Groups: []domain.Group{renamedAdmins}}); err != nil {
			t.Fatal(err)
		}

		after, _ := repo.GetByUsername(ctx, userAlice)
		if !slices.Equal(groupKeys(after.Groups), []string{"cn=admins,ou=groups|Administrators", "cn=ops,ou=groups|ops"}) ||
			after.Groups[0].ID != stored.Groups[0].ID {
			t.Errorf("after group rename: %+v", after.Groups)
		}

		if _, err := repo.Upsert(ctx, domain.User{DirectoryID: "upper-group", Username: "dave", Groups: []domain.Group{{DN: "CN=X", Name: "X"}}}); err == nil {
			t.Error("DB must reject non-lowercase group DNs")
		}
	})

	t.Run("an update changes the user in place and leaves its groups", func(t *testing.T) {
		// Nil groups are stored as empty.
		alice.Email, alice.Groups = emailNew, nil
		if _, err := repo.Upsert(domain.WithActor(ctx, "editor"), alice); err != nil {
			t.Fatal(err)
		}

		updated, _ := repo.GetByUsername(ctx, userAlice)
		if updated.Email != emailNew || len(updated.Groups) != 0 || updated.Groups == nil {
			t.Errorf("after update: %+v", updated)
		}

		if updated.CreatedBy != userAdmin || !updated.CreatedAt.Equal(stored.CreatedAt) || updated.UpdatedBy != "editor" || !updated.UpdatedAt.After(stored.UpdatedAt) {
			t.Errorf("meta after update: %+v (before %+v)", updated.Meta, stored.Meta)
		}
	})

	t.Run("a disabled user is enabled again by an upsert", func(t *testing.T) {
		if err := repo.Disable(noActor, aliceID); !errors.Is(err, domain.ErrNoActor) {
			t.Errorf("Disable without actor: %v", err)
		}

		if err := repo.Disable(ctx, aliceID); err != nil {
			t.Fatal(err)
		}

		if got, _ := repo.GetByUsername(ctx, userAlice); !got.Disabled {
			t.Error("expected disabled")
		}

		if _, err := repo.Upsert(ctx, alice); err != nil {
			t.Fatal(err)
		}

		if got, _ := repo.GetByUsername(ctx, userAlice); got.Disabled {
			t.Error("upsert must re-enable")
		}

		for _, id := range []string{missingID, "missing"} {
			if err := repo.Disable(ctx, id); !errors.Is(err, domain.ErrUserNotFound) {
				t.Errorf("Disable(%q): %v", id, err)
			}
		}
	})

	t.Run("a new directory entry takes over a username", func(t *testing.T) {
		var err error
		if bobID, err = repo.Upsert(ctx, domain.User{DirectoryID: "b", Username: userAlice}); err != nil {
			t.Fatal(err)
		}

		if got, _ := repo.GetByUsername(ctx, userAlice); got.ID != bobID {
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
	})

	t.Run("soft-deleted users are gone for every lookup and cannot be upserted", func(t *testing.T) {
		if _, err := pool.Exec(ctx, `UPDATE users SET deleted_at = now() WHERE id = $1`, bobID); err == nil {
			t.Error("DB must reject a write without app.actor")
		}

		softDelete(ctx, t, pool, "users", bobID)

		if _, err := repo.GetByID(ctx, bobID); !errors.Is(err, domain.ErrUserNotFound) {
			t.Errorf("GetByID deleted: %v", err)
		}

		if _, err := repo.GetByUsername(ctx, userAlice); !errors.Is(err, domain.ErrUserNotFound) {
			t.Errorf("GetByUsername deleted: %v", err)
		}

		if users, _ := repo.List(ctx); len(users) != 2 {
			t.Errorf("List includes deleted: %+v", users)
		}

		if err := repo.Disable(ctx, bobID); !errors.Is(err, domain.ErrUserNotFound) {
			t.Errorf("Disable deleted: %v", err)
		}

		if _, err := repo.Upsert(ctx, domain.User{DirectoryID: "b", Username: userBob}); !errors.Is(err, domain.ErrUserNotFound) {
			t.Errorf("Upsert deleted: %v", err)
		}
	})
}

// softDelete sets deleted_at of the row with id in table, as actor "admin".
func softDelete(ctx context.Context, t *testing.T, pool *pgxpool.Pool, table, id string) {
	t.Helper()

	err := pgx.BeginFunc(ctx, pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT set_config('app.actor', 'admin', true)`); err != nil {
			return err
		}

		_, err := tx.Exec(ctx, `UPDATE `+pgx.Identifier{table}.Sanitize()+` SET deleted_at = now() WHERE id = $1`, id)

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

func TestUserRepository_GetByEmail(t *testing.T) {
	t.Parallel()

	repo := postgres.NewUserRepository(newPool(t))
	ctx := asActor(t, userAdmin)
	ids := map[string]string{}

	for name, email := range map[string]string{
		"single": "Single@example.com", "twin1": "twin@example.com", "twin2": "TWIN@example.com",
		"left": "reused@example.com", "joined": "reused@example.com", "vanished": "gone@example.com", "none": "",
	} {
		id, err := repo.Upsert(ctx, domain.User{DirectoryID: name, Username: name, Email: email})
		if err != nil {
			t.Fatal(err)
		}

		ids[name] = id
	}

	for _, name := range []string{"left", "vanished"} {
		if err := repo.Disable(ctx, ids[name]); err != nil {
			t.Fatal(err)
		}
	}

	for _, tc := range []struct {
		email, want string
		wantErr     error
	}{
		{"single@EXAMPLE.com", "single", nil},
		{"twin@example.com", "", domain.ErrUserAmbiguous},
		{"reused@example.com", "joined", nil},
		{"gone@example.com", "vanished", nil},
		{"nobody@example.com", "", domain.ErrUserNotFound},
		{"", "", domain.ErrUserNotFound},
	} {
		u, err := repo.GetByEmail(ctx, tc.email)
		if !errors.Is(err, tc.wantErr) || u.Username != tc.want {
			t.Errorf("GetByEmail(%q) = %q, %v; want %q, %v", tc.email, u.Username, err, tc.want, tc.wantErr)
		}
	}
}
