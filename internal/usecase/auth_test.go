package usecase_test

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"testing"
	"time"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// errDown is a backend failure.
var errDown = errors.New("down")

var alice = domain.User{ID: "uuid-a", DirectoryID: "a", Username: userAlice, Email: "a@example.com", Name: "Alice", Groups: []domain.Group{{DN: "cn=admins", Name: groupAdmins}}}

func TestAuthenticateCertificate(t *testing.T) {
	t.Parallel()

	disabled := alice
	disabled.Disabled = true

	tests := []struct {
		name       string
		repo       *fakeRepo
		dir        *fakeDir
		wantUnauth bool
		wantErr    bool
		wantInsert bool
	}{
		{name: "known user", repo: newFakeRepo(alice), dir: &fakeDir{}},
		{name: "first login imports from LDAP", repo: newFakeRepo(), dir: &fakeDir{users: []domain.User{alice}}, wantInsert: true},
		{name: "not in DB nor LDAP", repo: newFakeRepo(), dir: &fakeDir{}, wantUnauth: true},
		{name: "disabled", repo: newFakeRepo(disabled), dir: &fakeDir{users: []domain.User{alice}}, wantUnauth: true},
		{name: "LDAP down", repo: newFakeRepo(), dir: &fakeDir{err: errors.New("down")}, wantErr: true},
		{name: "DB down", repo: &fakeRepo{byID: map[string]domain.User{}, err: errors.New("down")}, dir: &fakeDir{}, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			s := usecase.NewAuthService(fakeVerifier{}, tc.repo, tc.dir)
			p, err := s.AuthenticateCertificate(t.Context(), userAlice)

			switch {
			case tc.wantUnauth:
				if !errors.Is(err, domain.ErrUnauthenticated) {
					t.Fatalf("want ErrUnauthenticated, got %v", err)
				}

				return
			case tc.wantErr:
				if err == nil || errors.Is(err, domain.ErrUnauthenticated) {
					t.Fatalf("want backend error, got %v", err)
				}

				return
			}

			if err != nil {
				t.Fatal(err)
			}

			if p.Subject != "uuid-a" || p.Username != userAlice || p.Email != "a@example.com" || !slices.Equal(p.Groups, []string{groupAdmins}) {
				t.Errorf("principal %+v", p)
			}

			if got := tc.repo.upserts > 0; got != tc.wantInsert {
				t.Errorf("inserted = %v, want %v", got, tc.wantInsert)
			}

			if tc.wantInsert && !slices.Equal(tc.repo.writeActors(), []string{userAlice}) {
				t.Errorf("import actors = %v, want the user logging in", tc.repo.writeActors())
			}
		})
	}
}

func TestAuthenticateSubject(t *testing.T) {
	t.Parallel()

	disabled := alice
	disabled.Disabled = true

	tests := []struct {
		name    string
		repo    *fakeRepo
		dir     *fakeDir
		sub     string
		wantErr error
	}{
		{name: "known user", repo: newFakeRepo(alice), sub: "a"},
		{name: "not imported, even if in LDAP", repo: newFakeRepo(), dir: &fakeDir{users: []domain.User{alice}}, sub: "a", wantErr: domain.ErrUnauthenticated},
		{name: "the API's own user ID is no subject", repo: newFakeRepo(alice), sub: "uuid-a", wantErr: domain.ErrUnauthenticated},
		{name: "empty subject", repo: newFakeRepo(alice), wantErr: domain.ErrUnauthenticated},
		{name: "disabled", repo: newFakeRepo(disabled), sub: "a", wantErr: domain.ErrUnauthenticated},
		{name: "DB down", repo: &fakeRepo{byID: map[string]domain.User{}, err: errDown}, sub: "a", wantErr: errDown},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			dir := tc.dir
			if dir == nil {
				dir = &fakeDir{}
			}

			p, err := usecase.NewAuthService(fakeVerifier{}, tc.repo, dir).AuthenticateSubject(t.Context(), tc.sub)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}

				return
			}

			if err != nil {
				t.Fatal(err)
			}

			if p.Subject != "a" || p.Username != userAlice || !slices.Equal(p.Groups, []string{groupAdmins}) || p.Claims != nil {
				t.Errorf("principal %+v", p)
			}
		})
	}
}

func TestUsernamesAreLowercase(t *testing.T) {
	t.Parallel()

	mixed := domain.User{DirectoryID: "m", Username: "Alice.Mixed", Groups: []domain.Group{{DN: "cn=g", Name: "g"}}}

	t.Run("first login stores lowercase, any case matches", func(t *testing.T) {
		t.Parallel()

		repo := newFakeRepo()
		s := usecase.NewAuthService(fakeVerifier{}, repo, &fakeDir{users: []domain.User{mixed}})

		p, err := s.AuthenticateCertificate(t.Context(), "ALICE.mixed")
		if err != nil {
			t.Fatal(err)
		}

		if p.Username != userAliceMixed || repo.get("uuid-m").Username != userAliceMixed {
			t.Errorf("principal %q, stored %q", p.Username, repo.get("uuid-m").Username)
		}
		// Second login with different case hits the DB without a new import.
		if _, err := s.AuthenticateCertificate(t.Context(), "Alice.Mixed"); err != nil {
			t.Fatal(err)
		}

		if repo.upserts != 1 {
			t.Errorf("upserts = %d, want 1", repo.upserts)
		}
	})
	t.Run("bearer preferred_username is matched lowercase", func(t *testing.T) {
		t.Parallel()

		lower := alice // stored lowercase

		s := usecase.NewAuthService(fakeVerifier{p: domain.Principal{Subject: "x", Username: "ALICE"}}, newFakeRepo(lower), &fakeDir{})
		if _, err := s.AuthenticateBearer(t.Context(), "tok"); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("sync stores lowercase", func(t *testing.T) {
		t.Parallel()

		repo := newFakeRepo(domain.User{ID: "uuid-m", DirectoryID: "m", Username: userAliceMixed})

		s := usecase.NewUserSync(repo, &fakeDir{users: []domain.User{mixed}}, time.Minute, slog.New(slog.DiscardHandler))
		if err := s.SyncOnce(t.Context()); err != nil {
			t.Fatal(err)
		}

		if got := repo.get("uuid-m").Username; got != userAliceMixed {
			t.Errorf("stored %q", got)
		}
	})
}

func TestAuthenticateBearer(t *testing.T) {
	t.Parallel()

	tokenP := domain.Principal{Subject: oidcSubject, Username: userAlice, Groups: []string{"from-token"}}

	t.Run("imports on first login, keeps token principal", func(t *testing.T) {
		t.Parallel()

		repo := newFakeRepo()
		s := usecase.NewAuthService(fakeVerifier{p: tokenP}, repo, &fakeDir{users: []domain.User{alice}})

		p, err := s.AuthenticateBearer(t.Context(), "tok")
		if err != nil {
			t.Fatal(err)
		}

		if p.Subject != oidcSubject || p.Groups[0] != "from-token" {
			t.Errorf("principal %+v", p)
		}

		if repo.get("uuid-a").Username != userAlice {
			t.Error("user not imported")
		}
	})
	t.Run("not in LDAP", func(t *testing.T) {
		t.Parallel()

		s := usecase.NewAuthService(fakeVerifier{p: tokenP}, newFakeRepo(), &fakeDir{})
		if _, err := s.AuthenticateBearer(t.Context(), "tok"); !errors.Is(err, domain.ErrUnauthenticated) {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("no preferred_username", func(t *testing.T) {
		t.Parallel()

		s := usecase.NewAuthService(fakeVerifier{p: domain.Principal{Subject: "x"}}, newFakeRepo(alice), &fakeDir{})
		if _, err := s.AuthenticateBearer(t.Context(), "tok"); !errors.Is(err, domain.ErrUnauthenticated) {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("invalid token", func(t *testing.T) {
		t.Parallel()

		s := usecase.NewAuthService(fakeVerifier{err: domain.ErrUnauthenticated}, newFakeRepo(alice), &fakeDir{})
		if _, err := s.AuthenticateBearer(t.Context(), "tok"); !errors.Is(err, domain.ErrUnauthenticated) {
			t.Fatalf("got %v", err)
		}
	})
}

// subA is the subject whose tokens fakeLogouts revokes.
const subA = "sub-a"

// fakeLogouts revokes the tokens of one subject issued before a time.
type fakeLogouts struct {
	subject, sid string
	before       time.Time
}

func (f fakeLogouts) Revoked(subject, sid string, issuedAt time.Time) bool {
	return subject == f.subject && sid == f.sid && issuedAt.Before(f.before)
}

func TestNewTokenRevocations(t *testing.T) {
	t.Parallel()

	now := time.Now()
	revocations := usecase.NewTokenRevocations(fakeLogouts{subject: subA, sid: "s1", before: now})
	token := map[string]any{"sub": subA}

	tests := []struct {
		name     string
		p        domain.Principal
		expected bool
	}{
		{"revoked token", domain.Principal{Subject: subA, ProviderSID: "s1", IssuedAt: now.Add(-time.Minute), Claims: token}, true},
		{"token issued after", domain.Principal{Subject: subA, ProviderSID: "s1", IssuedAt: now.Add(time.Minute), Claims: token}, false},
		{"other subject", domain.Principal{Subject: "sub-b", ProviderSID: "s1", Claims: token}, false},
		// Proxy auth and MCP tokens carry no access token to revoke.
		{"no access token", domain.Principal{Subject: subA, ProviderSID: "s1"}, false},
		{"no subject", domain.Principal{Claims: token}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := revocations.Revoked(tc.p); got != tc.expected {
				t.Errorf("Revoked = %v, want %v", got, tc.expected)
			}
		})
	}
}

func TestAuthenticateCertificate_Email(t *testing.T) {
	t.Parallel()

	disabled := alice
	disabled.Disabled = true

	imports := &fakeDir{users: []domain.User{alice}}

	tests := []struct {
		name, commonName string
		repo             *fakeRepo
		dir              *fakeDir
		wantErr          error
		wantInsert       bool
	}{
		{name: "known user, any case", commonName: "A@Example.com", repo: newFakeRepo(alice), dir: &fakeDir{}},
		{name: "first login imports from LDAP", commonName: alice.Email, repo: newFakeRepo(), dir: imports, wantInsert: true},
		{name: "the username does not count", commonName: userAlice, repo: newFakeRepo(alice), dir: imports, wantErr: domain.ErrUnauthenticated},
		{name: "disabled", commonName: alice.Email, repo: newFakeRepo(disabled), dir: imports, wantErr: domain.ErrUnauthenticated},
		{name: "several users in the DB", commonName: alice.Email, repo: &fakeRepo{err: domain.ErrUserAmbiguous}, dir: imports, wantErr: domain.ErrUnauthenticated},
		{name: "several users in LDAP", commonName: alice.Email, repo: newFakeRepo(), dir: &fakeDir{err: domain.ErrUserAmbiguous}, wantErr: domain.ErrUnauthenticated},
		{name: "DB down", commonName: alice.Email, repo: &fakeRepo{err: errDown}, dir: imports, wantErr: errDown},
		{name: "LDAP down", commonName: alice.Email, repo: newFakeRepo(), dir: &fakeDir{err: errDown}, wantErr: errDown},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			s := usecase.NewAuthService(fakeVerifier{}, tc.repo, tc.dir)
			s.SetCertificateEmails(true)

			p, err := s.AuthenticateCertificate(t.Context(), tc.commonName)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}

			if errors.Is(tc.wantErr, errDown) && errors.Is(err, domain.ErrUnauthenticated) {
				t.Errorf("a backend failure counts as unauthenticated: %v", err)
			}

			if tc.wantErr == nil && p.Username != userAlice {
				t.Errorf("principal %+v", p)
			}

			if got := tc.repo.upserts > 0; got != tc.wantInsert {
				t.Errorf("inserted = %v, want %v", got, tc.wantInsert)
			}
		})
	}

	t.Run("a further address of the LDAP entry", func(t *testing.T) {
		t.Parallel()

		repo := newFakeRepo()
		s := usecase.NewAuthService(fakeVerifier{}, repo, furtherAddress{})
		s.SetCertificateEmails(true)

		if _, err := s.AuthenticateCertificate(t.Context(), "alias@example.com"); !errors.Is(err, domain.ErrUnauthenticated) || repo.upserts != 0 {
			t.Errorf("err = %v with %d imports, want ErrUnauthenticated and none", err, repo.upserts)
		}
	})
}

// furtherAddress finds alice by any address, like an LDAP entry with several.
type furtherAddress struct{ *fakeDir }

func (furtherAddress) FindByEmail(context.Context, string) (domain.User, error) { return alice, nil }
