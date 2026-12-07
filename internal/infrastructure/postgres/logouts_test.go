package postgres_test

import (
	"testing"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/postgres"
)

func TestLogoutRepository(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	ctx := t.Context()
	repo := postgres.NewLogoutRepository(pool)
	now := time.Now().UTC().Truncate(time.Microsecond)

	l := domain.ProviderLogout{ID: "l1", Issuer: "https://idp/", Subject: userAlice, SID: "s1", IssuedAt: now, Origin: "api"}
	if added, err := repo.Add(ctx, l, true); err != nil || !added {
		t.Fatalf("Add = %t, %v", added, err)
	}

	if added, err := repo.Add(ctx, l, true); err != nil || added {
		t.Fatalf("Add again = %t, %v; want not added", added, err)
	}

	old := domain.ProviderLogout{ID: "l0", Issuer: "https://idp/", SID: "s0", IssuedAt: now.Add(-48 * time.Hour), Origin: "tiles"}
	if _, err := repo.Add(ctx, old, false); err != nil {
		t.Fatal(err)
	}

	pending, err := repo.Unannounced(ctx)
	if err != nil || len(pending) != 1 || pending[0].ID != l.ID || pending[0].Subject != l.Subject ||
		pending[0].SID != l.SID || pending[0].Issuer != l.Issuer || pending[0].Origin != l.Origin ||
		!pending[0].IssuedAt.Equal(l.IssuedAt) {
		t.Fatalf("Unannounced = %+v, %v", pending, err)
	}

	if err := repo.MarkAnnounced(ctx, "l1"); err != nil {
		t.Fatal(err)
	}

	if pending, err := repo.Unannounced(ctx); err != nil || len(pending) != 0 {
		t.Fatalf("Unannounced after marking = %+v, %v", pending, err)
	}

	if list, err := repo.Since(ctx, now.Add(-time.Hour)); err != nil || len(list) != 1 || list[0].ID != "l1" {
		t.Fatalf("Since = %+v, %v", list, err)
	}

	if err := repo.DeleteBefore(ctx, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}

	if list, err := repo.Since(ctx, time.Time{}); err != nil || len(list) != 1 {
		t.Fatalf("after DeleteBefore = %+v, %v", list, err)
	}
}

func TestSessionRepositoryEndForLogout(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	ctx := t.Context()
	repo := postgres.NewSessionRepository(pool)

	create := func(username, subject, sid string) string {
		t.Helper()

		s, err := repo.Create(ctx, domain.Session{
			Username: username, Subject: subject, ProviderSID: sid,
			FunctionID: domain.AllPermissionsFunctionID, FunctionName: "All", ScopeName: domain.GlobalScopeName,
		})
		if err != nil {
			t.Fatal(err)
		}

		if s.Subject != subject || s.ProviderSID != sid {
			t.Fatalf("created %+v", s)
		}

		return s.ID
	}
	aliceS1 := create(userAlice, "sub-a", "s1")
	aliceS2 := create(userAlice, "sub-a", "s2")
	aliceNoSID := create(userAlice, "sub-a", "")
	bob := create(userBob, "sub-b", "s3")

	now := time.Now()

	ended, err := repo.EndForLogout(ctx, domain.ProviderLogout{Subject: "sub-a", SID: "s1", IssuedAt: now}, now)
	if err != nil {
		t.Fatal(err)
	}
	// s1 by sid, and the session without a sid by subject.
	if ended != 2 {
		t.Errorf("ended %d sessions, want 2", ended)
	}

	for id, wantEnded := range map[string]bool{aliceS1: true, aliceS2: false, aliceNoSID: true, bob: false} {
		s, err := repo.Get(ctx, id)
		if err != nil {
			t.Fatal(err)
		}

		if s.Ended() != wantEnded || (wantEnded && s.EndReason != domain.SessionLogout) {
			t.Errorf("session %s (%s): ended %t reason %q, want ended %t", id, s.ProviderSID, s.Ended(), s.EndReason, wantEnded)
		}
	}

	// A logout issued before a session started leaves it alone.
	ended, err = repo.EndForLogout(ctx, domain.ProviderLogout{Subject: "sub-b", IssuedAt: now.Add(-time.Hour)}, now)
	if err != nil || ended != 0 {
		t.Errorf("earlier logout ended %d, %v", ended, err)
	}

	ended, err = repo.EndForLogout(ctx, domain.ProviderLogout{Subject: "sub-b", IssuedAt: now}, now)
	if err != nil || ended != 1 {
		t.Errorf("logout of bob ended %d, %v", ended, err)
	}
}
