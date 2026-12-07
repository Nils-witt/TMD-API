package usecase_test

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/testutil"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

func TestUserSyncRunSyncsImmediately(t *testing.T) {
	t.Parallel()

	repo := newFakeRepo(alice)
	renamed := domain.User{DirectoryID: alice.DirectoryID, Username: userAlice2}
	// The interval is far longer than the test, so only the startup sync can
	// apply the rename.
	s := usecase.NewUserSync(repo, &fakeDir{users: []domain.User{renamed}}, time.Hour, slog.New(slog.DiscardHandler))

	ctx, cancel := context.WithCancel(t.Context())

	done := make(chan struct{})
	go func() {
		defer close(done)

		s.Run(ctx)
	}()

	testutil.Eventually(t, 5*time.Second, "the sync on startup", func() bool { return repo.get(alice.ID).Username == userAlice2 })

	cancel()

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
}

func TestUserSyncOnce(t *testing.T) {
	t.Parallel()

	renamed := domain.User{DirectoryID: "a", Username: userAlice2, Groups: []domain.Group{{DN: "cn=g", Name: "g"}}}
	gone := domain.User{ID: "uuid-b", DirectoryID: "b", Username: userBob}
	back := domain.User{ID: "uuid-c", DirectoryID: "c", Username: "carol", Disabled: true}
	flaky := domain.User{ID: "uuid-d", DirectoryID: "d", Username: "dave"}

	repo := newFakeRepo(alice, gone, back, flaky)
	dir := &fakeDir{
		users:  []domain.User{renamed, {DirectoryID: "c", Username: "carol"}, flaky},
		errIDs: map[string]bool{"d": true},
	}

	s := usecase.NewUserSync(repo, dir, time.Minute, slog.New(slog.DiscardHandler))
	if err := s.SyncOnce(t.Context()); err != nil {
		t.Fatal(err)
	}

	if u := repo.get("uuid-a"); u.Username != userAlice2 || u.Disabled {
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

	if len(repo.byID) != 4 {
		t.Errorf("sync must update users in place, have %d users", len(repo.byID))
	}

	for _, a := range repo.writeActors() {
		if a != domain.SystemActor {
			t.Errorf("sync write attributed to %q, want %q", a, domain.SystemActor)
		}
	}
}
