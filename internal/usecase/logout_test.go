package usecase_test

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/testutil"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

type fakeLogoutVerifier struct {
	l   domain.ProviderLogout
	err error
}

func (f fakeLogoutVerifier) VerifyLogoutToken(context.Context, string) (domain.ProviderLogout, error) {
	return f.l, f.err
}

type fakeLogoutRepo struct {
	mu        sync.Mutex
	logouts   map[string]domain.ProviderLogout
	announced map[string]bool
	err       error
}

func newFakeLogoutRepo() *fakeLogoutRepo {
	return &fakeLogoutRepo{logouts: map[string]domain.ProviderLogout{}, announced: map[string]bool{}}
}

func (r *fakeLogoutRepo) Add(_ context.Context, l domain.ProviderLogout, announce bool) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.err != nil {
		return false, r.err
	}

	if _, ok := r.logouts[l.ID]; ok {
		return false, nil
	}

	r.logouts[l.ID] = l
	r.announced[l.ID] = !announce

	return true, nil
}

func (r *fakeLogoutRepo) Since(_ context.Context, t time.Time) ([]domain.ProviderLogout, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	var out []domain.ProviderLogout

	for _, l := range r.logouts {
		if l.IssuedAt.After(t) {
			out = append(out, l)
		}
	}

	return out, nil
}

func (r *fakeLogoutRepo) Unannounced(context.Context) ([]domain.ProviderLogout, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	var out []domain.ProviderLogout

	for id, done := range r.announced {
		if !done {
			out = append(out, r.logouts[id])
		}
	}

	return out, nil
}

func (r *fakeLogoutRepo) MarkAnnounced(_ context.Context, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.announced[id] = true

	return nil
}

func (r *fakeLogoutRepo) DeleteBefore(_ context.Context, t time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()

	for id, l := range r.logouts {
		if l.IssuedAt.Before(t) {
			delete(r.logouts, id)
			delete(r.announced, id)
		}
	}

	return nil
}

func (r *fakeLogoutRepo) isAnnounced(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()

	return r.announced[id]
}

type fakeSessionEnder struct {
	mu    sync.Mutex
	ended []string
}

func (f *fakeSessionEnder) EndForLogout(_ context.Context, l domain.ProviderLogout, _ time.Time) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.ended = append(f.ended, l.ID)

	return 1, nil
}

type fakeBroadcaster struct {
	mu        sync.Mutex
	published []domain.ProviderLogout
	err       error
}

func (f *fakeBroadcaster) Publish(_ context.Context, l domain.ProviderLogout) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.err != nil {
		return f.err
	}

	f.published = append(f.published, l)

	return nil
}

func (f *fakeBroadcaster) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return len(f.published)
}

func discardLogger() *slog.Logger { return slog.New(slog.DiscardHandler) }

func tokenPrincipal(subject, sid string, issuedAt time.Time) domain.Principal {
	return domain.Principal{Subject: subject, ProviderSID: sid, IssuedAt: issuedAt, Claims: map[string]any{}}
}

func TestLogoutServiceBackchannelLogout(t *testing.T) {
	t.Parallel()

	at := time.Now().Add(-time.Minute)
	l := domain.ProviderLogout{ID: "l1", Issuer: "https://idp/", Subject: userAlice, IssuedAt: at}
	repo, sessions, bus := newFakeLogoutRepo(), &fakeSessionEnder{}, &fakeBroadcaster{}
	s := usecase.NewLogoutService(usecase.LogoutDeps{
		Verifier: fakeLogoutVerifier{l: l}, Repo: repo, Sessions: sessions, Broadcast: bus, Log: discardLogger(),
	})

	if err := s.BackchannelLogout(t.Context(), "token"); err != nil {
		t.Fatal(err)
	}

	if got := repo.logouts["l1"]; got.Origin != usecase.LogoutOrigin {
		t.Errorf("stored %+v, want origin %q", got, usecase.LogoutOrigin)
	}

	if !slices.Equal(sessions.ended, []string{"l1"}) {
		t.Errorf("sessions ended for %v", sessions.ended)
	}

	if !s.Revoked(tokenPrincipal(userAlice, "", at.Add(-time.Second))) {
		t.Error("an older token of alice is not revoked")
	}

	if s.Revoked(tokenPrincipal(userAlice, "", at.Add(time.Second))) {
		t.Error("a newer token of alice is revoked")
	}

	if s.Revoked(tokenPrincipal(userBob, "", at.Add(-time.Second))) {
		t.Error("bob's token is revoked")
	}

	if s.Revoked(domain.Principal{Subject: userAlice}) {
		t.Error("a caller without a token (proxy auth) is revoked")
	}

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})

	go func() { s.Run(ctx); close(done) }()

	testutil.Eventually(t, 5*time.Second, "the logout to be announced", func() bool { return repo.isAnnounced("l1") })
	cancel()
	<-done

	if !repo.isAnnounced("l1") || bus.count() != 1 {
		t.Errorf("announced %t, published %d times", repo.isAnnounced("l1"), bus.count())
	}
}

func TestLogoutServiceKeepsUnannouncedWhenBrokerDown(t *testing.T) {
	t.Parallel()

	l := domain.ProviderLogout{ID: "l1", Subject: userAlice, IssuedAt: time.Now()}
	repo, bus := newFakeLogoutRepo(), &fakeBroadcaster{err: usecase.ErrBrokerUnavailable}

	s := usecase.NewLogoutService(usecase.LogoutDeps{
		Verifier: fakeLogoutVerifier{l: l}, Repo: repo, Sessions: &fakeSessionEnder{}, Broadcast: bus, Log: discardLogger(),
	})
	if err := s.BackchannelLogout(t.Context(), "token"); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()

	s.Run(ctx)

	if repo.isAnnounced("l1") {
		t.Error("marked announced although publishing failed")
	}
}

func TestLogoutServiceRejectsInvalidToken(t *testing.T) {
	t.Parallel()

	repo := newFakeLogoutRepo()

	s := usecase.NewLogoutService(usecase.LogoutDeps{
		Verifier: fakeLogoutVerifier{err: domain.ErrInvalid}, Repo: repo, Sessions: &fakeSessionEnder{}, Log: discardLogger(),
	})
	if err := s.BackchannelLogout(t.Context(), "bad"); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("err = %v, want domain.ErrInvalid", err)
	}

	if len(repo.logouts) != 0 {
		t.Error("stored a rejected logout")
	}
}

func TestLogoutServiceReceive(t *testing.T) {
	t.Parallel()

	now := time.Now()

	tests := []struct {
		name    string
		l       domain.ProviderLogout
		wantErr error
		stored  bool
	}{
		{"from another service", domain.ProviderLogout{ID: "x", SID: "s1", IssuedAt: now, Origin: "tiles"}, nil, true},
		{"expired", domain.ProviderLogout{ID: "x", Subject: "a", IssuedAt: now.Add(-48 * time.Hour)}, nil, false},
		{"no id", domain.ProviderLogout{Subject: "a", IssuedAt: now}, domain.ErrInvalid, false},
		{"no target", domain.ProviderLogout{ID: "x", IssuedAt: now}, domain.ErrInvalid, false},
		{"no time", domain.ProviderLogout{ID: "x", Subject: "a"}, domain.ErrInvalid, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			repo := newFakeLogoutRepo()

			s := usecase.NewLogoutService(usecase.LogoutDeps{
				Repo: repo, Sessions: &fakeSessionEnder{}, Broadcast: &fakeBroadcaster{}, Log: discardLogger(),
			})
			if err := s.Receive(t.Context(), tt.l); !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}

			if _, ok := repo.logouts["x"]; ok != tt.stored {
				t.Errorf("stored = %t, want %t", ok, tt.stored)
			}

			if tt.stored && repo.isAnnounced("x") != true {
				t.Error("a received logout is announced again")
			}
		})
	}
}

func TestLogoutServiceLoadsOtherInstancesLogouts(t *testing.T) {
	t.Parallel()

	repo := newFakeLogoutRepo()

	at := time.Now().Add(-time.Minute)
	if _, err := repo.Add(t.Context(), domain.ProviderLogout{ID: "old", Subject: userBob, IssuedAt: at.Add(-48 * time.Hour)}, false); err != nil {
		t.Fatal(err)
	}

	if _, err := repo.Add(t.Context(), domain.ProviderLogout{ID: "new", Subject: userAlice, IssuedAt: at}, false); err != nil {
		t.Fatal(err)
	}

	s := usecase.NewLogoutService(usecase.LogoutDeps{Repo: repo, Sessions: &fakeSessionEnder{}, Log: discardLogger()})
	if err := s.Load(t.Context()); err != nil {
		t.Fatal(err)
	}

	if !s.Revoked(tokenPrincipal(userAlice, "", at.Add(-time.Second))) {
		t.Error("a logout stored by another instance is not loaded")
	}

	if s.Revoked(tokenPrincipal(userBob, "", at.Add(-72*time.Hour))) {
		t.Error("an expired logout is loaded")
	}
}

func TestAuthenticateBearerRefusesRevokedToken(t *testing.T) {
	t.Parallel()

	at := time.Now()
	p := domain.Principal{Subject: oidcSubject, Username: userAlice, IssuedAt: at.Add(-time.Minute), Claims: map[string]any{}}
	repo := newFakeLogoutRepo()

	logouts := usecase.NewLogoutService(usecase.LogoutDeps{Repo: repo, Sessions: &fakeSessionEnder{}, Log: discardLogger()})
	if err := logouts.Receive(t.Context(), domain.ProviderLogout{ID: "x", Subject: oidcSubject, IssuedAt: at}); err != nil {
		t.Fatal(err)
	}

	s := usecase.NewAuthService(fakeVerifier{p: p}, newFakeRepo(alice), &fakeDir{})
	s.SetRevocations(logouts)

	if _, err := s.AuthenticateBearer(t.Context(), "tok"); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Fatalf("err = %v, want domain.ErrUnauthenticated", err)
	}
}
