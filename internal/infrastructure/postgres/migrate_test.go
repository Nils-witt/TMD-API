package postgres_test

import (
	"testing"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/postgres"
)

// TestMigrateEntitiesKeepsUsers checks that migration 00003 keeps existing
// users (the LDAP sync only refreshes known users) and that the sync can
// repopulate their groups afterwards.
func TestMigrateEntitiesKeepsUsers(t *testing.T) {
	t.Parallel()
	pool := newEmptyPool(t)

	ctx := t.Context()
	if err := postgres.MigrateTo(ctx, pool, 2); err != nil {
		t.Fatal(err)
	}

	if _, err := pool.Exec(ctx, `
INSERT INTO users (id, username, email, disabled) VALUES ('dir-a', 'alice', 'a@x', false), ('dir-b', NULL, '', true);
INSERT INTO groups (id, name) VALUES ('cn=admins', 'admins');
INSERT INTO user_groups VALUES ('dir-a', 'cn=admins');`); err != nil {
		t.Fatal(err)
	}

	if err := postgres.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}

	repo := postgres.NewUserRepository(pool)

	users, err := repo.List(ctx)
	if err != nil {
		t.Fatal(err)
	}

	if len(users) != 2 || users[0].DirectoryID != "dir-a" || users[0].Username != userAlice || users[0].Email != emailA ||
		users[1].DirectoryID != "dir-b" || !users[1].Disabled || users[0].ID == users[1].ID {
		t.Fatalf("users after migration: %+v", users)
	}

	for _, u := range users {
		if !isUUIDv7(u.ID) || u.CreatedBy != "system" || u.UpdatedBy != "system" || len(u.Groups) != 0 {
			t.Errorf("migrated user %+v", u)
		}
	}

	// The next sync upserts by directory ID and restores memberships.
	sync := domain.User{DirectoryID: "dir-a", Username: userAlice, Email: emailA, Groups: []domain.Group{{DN: dnAdmins, Name: groupAdmins}}}

	id, err := repo.Upsert(domain.WithActor(ctx, domain.SystemActor), sync)
	if err != nil || id != users[0].ID {
		t.Fatalf("sync upsert = %q, %v; want id %q", id, err, users[0].ID)
	}

	if u, _ := repo.GetByID(ctx, id); len(u.Groups) != 1 || u.Groups[0].DN != dnAdmins {
		t.Errorf("groups after sync: %+v", u.Groups)
	}

	// The migration rolls back to the text-keyed schema, keeping users.
	if err := postgres.MigrateDownTo(ctx, pool, 2); err != nil {
		t.Fatal(err)
	}

	var n int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM users WHERE id IN ('dir-a', 'dir-b')`).Scan(&n); err != nil || n != 2 {
		t.Errorf("users after down migration: %d, %v", n, err)
	}
}

// TestMigrateConcurrently checks that instances starting together on an empty
// database all migrate it without error (the advisory session lock serializes
// them) and leave a schema that passes Verify.
func TestMigrateConcurrently(t *testing.T) {
	t.Parallel()
	pool := newEmptyPool(t)
	ctx := t.Context()

	const instances = 3

	errs := make(chan error, instances)
	for range instances {
		go func() { errs <- postgres.Migrate(ctx, pool) }()
	}

	for range instances {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}

	if err := postgres.Verify(ctx, pool); err != nil {
		t.Fatal(err)
	}
}
