package usecase_test

import (
	"context"
	"errors"
	"testing"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

type fakeGroups struct {
	groups  map[string]domain.Group
	members map[string][]domain.User
	err     error
	// gotID records the ID passed to Get/Members.
	gotID string
}

func (f *fakeGroups) List(context.Context) ([]domain.Group, error) {
	if f.err != nil {
		return nil, f.err
	}
	var gs []domain.Group
	for _, g := range f.groups {
		gs = append(gs, g)
	}
	return gs, nil
}

func (f *fakeGroups) Get(_ context.Context, id string) (domain.Group, error) {
	f.gotID = id
	if f.err != nil {
		return domain.Group{}, f.err
	}
	g, ok := f.groups[id]
	if !ok {
		return domain.Group{}, domain.ErrGroupNotFound
	}
	return g, nil
}

func (f *fakeGroups) Members(_ context.Context, id string) ([]domain.User, error) {
	return f.members[id], nil
}

func TestGroupServiceList(t *testing.T) {
	t.Parallel()
	got, err := usecase.NewGroupService(&fakeGroups{}).List(t.Context())
	if err != nil || got == nil || len(got) != 0 {
		t.Errorf("empty list = %#v, %v; want non-nil empty", got, err)
	}

	boom := errors.New("db down")
	if _, err := usecase.NewGroupService(&fakeGroups{err: boom}).List(t.Context()); !errors.Is(err, boom) {
		t.Errorf("error not propagated: %v", err)
	}
}

func TestGroupServiceMembers(t *testing.T) {
	t.Parallel()
	admins := domain.Group{ID: "0196f3a0-0000-7000-8000-00000000000a", DN: "cn=admins,ou=groups,dc=example", Name: "admins"}
	empty := domain.Group{ID: "0196f3a0-0000-7000-8000-00000000000e", DN: "cn=empty,dc=example", Name: "empty"}
	repo := &fakeGroups{
		groups:  map[string]domain.Group{admins.ID: admins, empty.ID: empty},
		members: map[string][]domain.User{admins.ID: {{ID: "a", Username: "alice"}}},
	}
	s := usecase.NewGroupService(repo)

	g, members, err := s.Members(t.Context(), admins.ID)
	if err != nil {
		t.Fatal(err)
	}
	if repo.gotID != admins.ID || g != admins || len(members) != 1 || members[0].ID != "a" {
		t.Errorf("got id %q, group %+v, members %+v", repo.gotID, g, members)
	}

	if _, members, err := s.Members(t.Context(), empty.ID); err != nil || members == nil || len(members) != 0 {
		t.Errorf("group without members = %#v, %v; want non-nil empty", members, err)
	}

	for _, id := range []string{"0196f3a0-0000-7000-8000-0000000000ff", admins.DN, "not a uuid", ""} {
		if _, _, err := s.Members(t.Context(), id); !errors.Is(err, domain.ErrGroupNotFound) {
			t.Errorf("Members(%q) error = %v, want ErrGroupNotFound", id, err)
		}
	}

	boom := errors.New("db down")
	if _, _, err := usecase.NewGroupService(&fakeGroups{err: boom}).Members(t.Context(), admins.ID); !errors.Is(err, boom) || errors.Is(err, domain.ErrGroupNotFound) {
		t.Errorf("backend error = %v", err)
	}
}
