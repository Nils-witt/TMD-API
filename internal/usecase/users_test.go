package usecase_test

import (
	"errors"
	"testing"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

func TestUserServiceList(t *testing.T) {
	t.Parallel()
	got, err := usecase.NewUserService(newFakeRepo()).List(t.Context())
	if err != nil || got == nil || len(got) != 0 {
		t.Errorf("empty list = %#v, %v; want non-nil empty", got, err)
	}

	boom := errors.New("db down")
	repo := newFakeRepo()
	repo.err = boom
	if _, err := usecase.NewUserService(repo).List(t.Context()); !errors.Is(err, boom) {
		t.Errorf("error not propagated: %v", err)
	}
}

func TestUserServiceGet(t *testing.T) {
	t.Parallel()
	s := usecase.NewUserService(newFakeRepo(alice))
	if u, err := s.Get(t.Context(), alice.ID); err != nil || u.Username != "alice" || len(u.Groups) != 1 {
		t.Errorf("Get = %+v, %v", u, err)
	}
	if _, err := s.Get(t.Context(), "missing"); !errors.Is(err, domain.ErrUserNotFound) {
		t.Errorf("Get unknown: %v", err)
	}
}
