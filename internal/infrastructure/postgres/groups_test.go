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
	ctx := t.Context()

	if got, err := groups.List(ctx); err != nil || len(got) != 0 {
		t.Fatalf("empty DB: %+v, %v", got, err)
	}
	if _, err := groups.Get(ctx, "cn=admins"); !errors.Is(err, domain.ErrGroupNotFound) {
		t.Fatalf("Get unknown: %v", err)
	}

	admins := domain.Group{ID: "cn=admins", Name: "admins"}
	ops := domain.Group{ID: "cn=ops", Name: "Ops"}
	for _, u := range []domain.User{
		{ID: "b", Username: "bob", Email: "b@x", Name: "Bob", Groups: []domain.Group{admins}},
		{ID: "a", Username: "alice", Groups: []domain.Group{admins, ops}},
		{ID: "c", Username: "carol", Groups: []domain.Group{ops}},
	} {
		if err := users.Upsert(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	if err := users.SetDisabled(ctx, "b", true); err != nil {
		t.Fatal(err)
	}

	if got, err := groups.List(ctx); err != nil || !slices.Equal(got, []domain.Group{ops, admins}) {
		t.Errorf("List = %+v, %v", got, err)
	}
	if got, err := groups.Get(ctx, ops.ID); err != nil || got != ops {
		t.Errorf("Get = %+v, %v", got, err)
	}

	members, err := groups.Members(ctx, admins.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := []domain.User{
		{ID: "a", Username: "alice"},
		{ID: "b", Username: "bob", Email: "b@x", Name: "Bob", Disabled: true},
	}
	if !slices.EqualFunc(members, want, func(a, b domain.User) bool {
		return a.ID == b.ID && a.Username == b.Username && a.Email == b.Email && a.Name == b.Name && a.Disabled == b.Disabled
	}) {
		t.Errorf("Members(admins) = %+v", members)
	}

	// Once carol and alice leave ops, it is no longer listed but still exists.
	for _, u := range []domain.User{{ID: "a", Username: "alice", Groups: []domain.Group{admins}}, {ID: "c", Username: "carol"}} {
		if err := users.Upsert(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := groups.List(ctx); err != nil || !slices.Equal(got, []domain.Group{admins}) {
		t.Errorf("List after leaving ops = %+v, %v", got, err)
	}
	if got, err := groups.Members(ctx, ops.ID); err != nil || len(got) != 0 {
		t.Errorf("Members(ops) = %+v, %v", got, err)
	}
	if _, err := groups.Get(ctx, ops.ID); err != nil {
		t.Errorf("Get(ops) after leaving: %v", err)
	}
}
