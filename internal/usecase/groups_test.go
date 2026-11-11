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
	admin := usecase.GroupViewer{IsAdmin: true}
	got, err := usecase.NewGroupService(&fakeGroups{}).List(t.Context(), admin)
	if err != nil || got == nil || len(got) != 0 {
		t.Errorf("empty list = %#v, %v; want non-nil empty", got, err)
	}

	boom := errors.New("db down")
	if _, err := usecase.NewGroupService(&fakeGroups{err: boom}).List(t.Context(), admin); !errors.Is(err, boom) {
		t.Errorf("error not propagated: %v", err)
	}

	ops := domain.Group{ID: "0196f3a0-0000-7000-8000-000000000001", Name: "ops"}
	dev := domain.Group{ID: "0196f3a0-0000-7000-8000-000000000002", Name: "dev"}
	s := usecase.NewGroupService(&fakeGroups{groups: map[string]domain.Group{ops.ID: ops, dev.ID: dev}})
	if got, err := s.List(t.Context(), usecase.GroupViewer{Groups: []string{"ops", "unknown"}}); err != nil || len(got) != 1 || got[0] != ops {
		t.Errorf("member list = %+v, %v; want only ops", got, err)
	}
	if got, err := s.List(t.Context(), usecase.GroupViewer{}); err != nil || got == nil || len(got) != 0 {
		t.Errorf("list without groups = %#v, %v; want non-nil empty", got, err)
	}
	if got, err := s.List(t.Context(), admin); err != nil || len(got) != 2 {
		t.Errorf("admin list = %+v, %v; want both", got, err)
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
	admin := usecase.GroupViewer{IsAdmin: true}

	g, members, err := s.Members(t.Context(), admin, admins.ID)
	if err != nil {
		t.Fatal(err)
	}
	if repo.gotID != admins.ID || g != admins || len(members) != 1 || members[0].ID != "a" {
		t.Errorf("got id %q, group %+v, members %+v", repo.gotID, g, members)
	}

	if _, members, err := s.Members(t.Context(), admin, empty.ID); err != nil || members == nil || len(members) != 0 {
		t.Errorf("group without members = %#v, %v; want non-nil empty", members, err)
	}

	for _, id := range []string{"0196f3a0-0000-7000-8000-0000000000ff", admins.DN, "not a uuid", ""} {
		if _, _, err := s.Members(t.Context(), admin, id); !errors.Is(err, domain.ErrGroupNotFound) {
			t.Errorf("Members(%q) error = %v, want ErrGroupNotFound", id, err)
		}
	}

	member := usecase.GroupViewer{Groups: []string{"admins"}}
	if _, members, err := s.Members(t.Context(), member, admins.ID); err != nil || len(members) != 1 {
		t.Errorf("member Members = %+v, %v", members, err)
	}
	if _, _, err := s.Members(t.Context(), member, empty.ID); !errors.Is(err, domain.ErrGroupNotFound) {
		t.Errorf("non-member Members error = %v, want ErrGroupNotFound", err)
	}

	boom := errors.New("db down")
	if _, _, err := usecase.NewGroupService(&fakeGroups{err: boom}).Members(t.Context(), admin, admins.ID); !errors.Is(err, boom) || errors.Is(err, domain.ErrGroupNotFound) {
		t.Errorf("backend error = %v", err)
	}
}
