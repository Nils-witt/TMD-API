package postgres_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/postgres"
)

func TestAuditLog(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	users, audit := postgres.NewUserRepository(pool), postgres.NewAuditLogRepository(pool)
	ctx := asActor(t, userAlice)

	list := func(f domain.AuditFilter) []domain.AuditEntry {
		t.Helper()

		if f.Limit == 0 {
			f.Limit = 100
		}

		es, err := audit.List(ctx, f)
		if err != nil {
			t.Fatal(err)
		}

		return es
	}

	// The migrations seed the map styles.
	seeded := len(list(domain.AuditFilter{}))

	admins := domain.Group{DN: dnAdmins, Name: groupAdmins}
	alice := domain.User{DirectoryID: "a", Username: userAlice, Email: emailA, Groups: []domain.Group{admins}}

	aliceID, err := users.Upsert(ctx, alice)
	if err != nil {
		t.Fatal(err)
	}

	groupID := mustUser(t, users, aliceID).Groups[0].ID

	// Insert: user create, group create, membership create, all by alice.
	all := list(domain.AuditFilter{})
	if len(all) != seeded+3 {
		t.Fatalf("after insert: %d entries: %+v", len(all), all)
	}

	userEntries := list(domain.AuditFilter{EntityType: "users", EntityID: aliceID})
	if len(userEntries) != 1 {
		t.Fatalf("user entries: %+v", userEntries)
	}

	created := userEntries[0]
	if created.Action != domain.AuditCreate || created.Actor != userAlice || !isUUIDv7(created.ID) || created.OccurredAt.IsZero() {
		t.Errorf("create entry: %+v", created)
	}

	if c := created.Changes; c["username"] != (domain.FieldChange{Old: nil, New: userAlice}) || c["email"].New != emailA || c["deleted_at"] != (domain.FieldChange{}) {
		t.Errorf("create changes: %+v", c)
	}

	for _, k := range []string{"created_at", "created_by", "updated_at", "updated_by"} {
		if _, ok := created.Changes[k]; ok {
			t.Errorf("metadata field %q recorded as change", k)
		}
	}

	if g := list(domain.AuditFilter{EntityType: "groups", EntityID: groupID}); len(g) != 1 || g[0].Action != domain.AuditCreate || g[0].Changes["dn"].New != dnAdmins {
		t.Errorf("group entries: %+v", g)
	}

	if m := list(domain.AuditFilter{EntityType: "user_groups", EntityID: aliceID}); len(m) != 1 || m[0].Action != domain.AuditCreate || m[0].Changes["group_id"].New != groupID {
		t.Errorf("membership entries: %+v", m)
	}

	// An identical upsert records nothing.
	if _, err := users.Upsert(asActor(t, domain.SystemActor), alice); err != nil {
		t.Fatal(err)
	}

	if n := len(list(domain.AuditFilter{})); n != seeded+3 {
		t.Errorf("no-op upsert recorded entries: %d", n)
	}

	// An update records only the changed fields; leaving the group deletes the
	// membership.
	alice.Email, alice.Groups = emailNew, nil
	if _, err := users.Upsert(asActor(t, domain.SystemActor), alice); err != nil {
		t.Fatal(err)
	}

	bySystem := list(domain.AuditFilter{Actor: domain.SystemActor})
	if len(bySystem) != 2 {
		t.Fatalf("system entries: %+v", bySystem)
	}
	// Newest first: the membership removal follows the user update.
	if e := bySystem[0]; e.EntityType != "user_groups" || e.Action != domain.AuditDelete || e.Changes["group_id"].Old != groupID {
		t.Errorf("membership removal: %+v", e)
	}

	if e := bySystem[1]; e.EntityType != "users" || e.Action != domain.AuditUpdate ||
		len(e.Changes) != 1 || e.Changes["email"] != (domain.FieldChange{Old: emailA, New: emailNew}) {
		t.Errorf("update entry: %+v", e)
	}

	// Disabling is an update of one field.
	if err := users.Disable(ctx, aliceID); err != nil {
		t.Fatal(err)
	}

	if e := list(domain.AuditFilter{EntityID: aliceID, Limit: 1})[0]; e.Changes["disabled"] != (domain.FieldChange{Old: false, New: true}) {
		t.Errorf("disable entry: %+v", e)
	}

	// Setting deleted_at is recorded as a delete.
	softDelete(t.Context(), t, pool, "users", aliceID)

	if e := list(domain.AuditFilter{EntityType: "users", Limit: 1})[0]; e.Action != domain.AuditDelete || e.Actor != userAdmin || e.Changes["deleted_at"].Old != nil || e.Changes["deleted_at"].New == nil {
		t.Errorf("soft delete entry: %+v", e)
	}

	// Keyset pagination walks all entries newest first without overlap.
	everything := list(domain.AuditFilter{})

	var paged []string

	for before := ""; ; {
		page := list(domain.AuditFilter{Before: before, Limit: 2})
		if len(page) == 0 {
			break
		}

		for _, e := range page {
			paged = append(paged, e.ID)
		}

		before = page[len(page)-1].ID
	}

	var ids []string
	for _, e := range everything {
		ids = append(ids, e.ID)
	}

	if !slices.Equal(paged, ids) || !slices.IsSortedFunc(ids, func(a, b string) int { return strings.Compare(b, a) }) {
		t.Errorf("paged %v, want %v (descending)", paged, ids)
	}
}

func mustUser(t *testing.T, repo *postgres.UserRepository, id string) domain.User {
	t.Helper()

	u, err := repo.GetByID(asActor(t, userAlice), id)
	if err != nil {
		t.Fatal(err)
	}

	return u
}
