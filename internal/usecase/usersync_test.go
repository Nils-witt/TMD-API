package usecase_test

import (
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

func TestUserSyncOnce(t *testing.T) {
	t.Parallel()
	renamed := domain.User{ID: "uuid-a", Username: "alice2", Groups: []domain.Group{{ID: "cn=g", Name: "g"}}}
	gone := domain.User{ID: "uuid-b", Username: "bob"}
	back := domain.User{ID: "uuid-c", Username: "carol", Disabled: true}
	flaky := domain.User{ID: "uuid-d", Username: "dave"}

	repo := newFakeRepo(alice, gone, back, flaky)
	dir := &fakeDir{
		users:  []domain.User{renamed, {ID: "uuid-c", Username: "carol"}, flaky},
		errIDs: map[string]bool{"uuid-d": true},
	}
	s := usecase.NewUserSync(repo, dir, time.Minute, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := s.SyncOnce(t.Context()); err != nil {
		t.Fatal(err)
	}

	if u := repo.get("uuid-a"); u.Username != "alice2" || u.Disabled {
		t.Errorf("updated user: %+v", u)
	}
	if u := repo.get("uuid-b"); !u.Disabled {
		t.Errorf("missing user should be disabled: %+v", u)
	}
	if u := repo.get("uuid-c"); u.Disabled {
		t.Errorf("returning user should be re-enabled: %+v", u)
	}
	if u := repo.get("uuid-d"); u.Username != flaky.Username || u.Disabled {
		t.Errorf("user with lookup error must stay untouched: %+v", u)
	}
}
