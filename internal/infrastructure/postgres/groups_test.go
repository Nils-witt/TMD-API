package postgres_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/postgres"
)

func TestGroupRepository(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	users, groups := postgres.NewUserRepository(pool), postgres.NewGroupRepository(pool)
	ctx := asActor(t, userAdmin)

	if got, err := groups.List(ctx); err != nil || len(got) != 0 {
		t.Fatalf("empty DB: %+v, %v", got, err)
	}

	for _, id := range []string{missingID, dnAdmins} {
		if _, err := groups.Get(ctx, id); !errors.Is(err, domain.ErrGroupNotFound) {
			t.Fatalf("Get(%q): %v", id, err)
		}

		if got, err := groups.Members(ctx, id); err != nil || len(got) != 0 {
			t.Fatalf("Members(%q) = %+v, %v", id, got, err)
		}
	}

	admins := domain.Group{DN: dnAdmins, Name: groupAdmins}
	ops := domain.Group{DN: "cn=ops", Name: "Ops"}
	ids := map[string]string{}

	for _, u := range []domain.User{
		{DirectoryID: "b", Username: userBob, Email: "b@x", Name: nameBob, Groups: []domain.Group{admins}},
		{DirectoryID: "a", Username: userAlice, Groups: []domain.Group{admins, ops}},
		{DirectoryID: "c", Username: userCarol, Groups: []domain.Group{ops}},
	} {
		id, err := users.Upsert(ctx, u)
		if err != nil {
			t.Fatal(err)
		}

		ids[u.DirectoryID] = id
	}

	if err := users.Disable(ctx, ids["b"]); err != nil {
		t.Fatal(err)
	}

	list, err := groups.List(ctx)
	if err != nil || !slices.Equal(groupKeys(list), []string{"cn=ops|Ops", "cn=admins|admins"}) {
		t.Fatalf("List = %+v, %v", list, err)
	}

	opsID, adminsID := list[0].ID, list[1].ID
	if got, err := groups.Get(ctx, opsID); err != nil || got.DN != ops.DN || got.Name != ops.Name || got.CreatedBy != userAdmin || got.CreatedAt.IsZero() {
		t.Errorf("Get = %+v, %v", got, err)
	}

	members, err := groups.Members(ctx, adminsID)
	if err != nil {
		t.Fatal(err)
	}

	want := []domain.User{
		{ID: ids["a"], DirectoryID: "a", Username: userAlice},
		{ID: ids["b"], DirectoryID: "b", Username: userBob, Email: "b@x", Name: nameBob, Disabled: true},
	}
	if !slices.EqualFunc(members, want, func(a, b domain.User) bool {
		return a.ID == b.ID && a.DirectoryID == b.DirectoryID && a.Username == b.Username && a.Email == b.Email &&
			a.Name == b.Name && a.Disabled == b.Disabled && a.CreatedBy == userAdmin
	}) {
		t.Errorf("Members(admins) = %+v", members)
	}

	// Once carol and alice leave ops, it is no longer listed but still exists.
	for _, u := range []domain.User{{DirectoryID: "a", Username: userAlice, Groups: []domain.Group{admins}}, {DirectoryID: "c", Username: userCarol}} {
		if _, err := users.Upsert(ctx, u); err != nil {
			t.Fatal(err)
		}
	}

	if got, err := groups.List(ctx); err != nil || !slices.Equal(groupKeys(got), []string{"cn=admins|admins"}) {
		t.Errorf("List after leaving ops = %+v, %v", got, err)
	}

	if got, err := groups.Members(ctx, opsID); err != nil || len(got) != 0 {
		t.Errorf("Members(ops) = %+v, %v", got, err)
	}

	if _, err := groups.Get(ctx, opsID); err != nil {
		t.Errorf("Get(ops) after leaving: %v", err)
	}

	// Soft-deleted groups and members are hidden.
	softDelete(t.Context(), t, pool, "users", ids["b"])

	if got, _ := groups.Members(ctx, adminsID); len(got) != 1 || got[0].ID != ids["a"] {
		t.Errorf("Members after deleting bob = %+v", got)
	}

	softDelete(t.Context(), t, pool, "groups", adminsID)

	if _, err := groups.Get(ctx, adminsID); !errors.Is(err, domain.ErrGroupNotFound) {
		t.Errorf("Get deleted group: %v", err)
	}

	if got, _ := groups.List(ctx); len(got) != 0 {
		t.Errorf("List includes deleted group: %+v", got)
	}

	if u, _ := users.GetByID(ctx, ids["a"]); len(u.Groups) != 0 {
		t.Errorf("user lists deleted group: %+v", u.Groups)
	}
}
