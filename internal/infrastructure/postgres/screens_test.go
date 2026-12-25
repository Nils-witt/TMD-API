package postgres_test

import (
	"crypto/sha256"
	"testing"
	"time"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/infrastructure/postgres"
	"nilswitt.dev/tmd-api/internal/usecase"
)

func registerScreen(t *testing.T, repo *postgres.ScreenRepository, name string) domain.Screen {
	t.Helper()

	return must[domain.Screen](t)(repo.Register(t.Context(), usecase.ScreenRegistration{
		Name: name, CredentialHash: sha256.Sum256([]byte(name)),
	}, 100))
}

func TestScreenRegister(t *testing.T) {
	t.Parallel()

	repo := postgres.NewScreenRepository(newPool(t), true)
	s := registerScreen(t, repo, "ABC-234")

	if got := must[domain.Screen](t)(repo.ByCredential(t.Context(), sha256.Sum256([]byte("ABC-234")))); got.ID != s.ID || got.Link != nil {
		t.Errorf("by credential %+v", got)
	}

	_, err := repo.ByCredential(t.Context(), sha256.Sum256([]byte("other")))
	wantErr(t, err, domain.ErrNotFound)

	_, err = repo.Register(t.Context(), usecase.ScreenRegistration{Name: "ABC-234", CredentialHash: sha256.Sum256([]byte("x"))}, 100)
	wantErr(t, err, domain.ErrDuplicate)

	_, err = repo.Register(t.Context(), usecase.ScreenRegistration{Name: "ABC-235", CredentialHash: sha256.Sum256([]byte("y"))}, 1)
	wantErr(t, err, domain.ErrTooManyScreens)
}

// TestScreenExpiry ends a link by time: it counts as unlinked at once, and
// the sweep forgets what it held.
func TestScreenExpiry(t *testing.T) {
	t.Parallel()

	pool := newPool(t)
	addUsers(t, pool, userAdmin)

	repo := postgres.NewScreenRepository(pool, true)
	s := registerScreen(t, repo, "ABC-234")
	ctx, now := asActor(t, userAdmin), time.Now()
	link := func(until time.Time) func(*domain.ScreenLink) (*domain.ScreenLink, error) {
		return func(l *domain.ScreenLink) (*domain.ScreenLink, error) {
			if l != nil {
				t.Errorf("already linked: %+v", l)
			}

			return &domain.ScreenLink{
				LinkedAt: now, ExpiresAt: until, LinkedBy: userAdmin, MapSender: userAdmin, Messages: true,
				State: domain.ScreenState{Map: &domain.ScreenMap{Zoom: 3}},
			}, nil
		}
	}

	got := must[domain.Screen](t)(repo.Update(ctx, s.ID, now, link(now.Add(time.Hour))))
	if got.Link == nil || got.Link.LinkedBy != userAdmin || got.Link.MapSenderSubject != "dir-"+userAdmin || got.Link.State.Map == nil {
		t.Fatalf("linked %+v", got.Link)
	}

	later := now.Add(2 * time.Hour)
	if got.Current(later).Link != nil {
		t.Error("the link outlives its end")
	}

	// An expired link can be replaced before it is swept.
	must[domain.Screen](t)(repo.Update(ctx, s.ID, later, link(later.Add(time.Hour))))

	if err := repo.Sweep(t.Context(), later.Add(2*time.Hour), now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}

	list := must[[]domain.Screen](t)(repo.List(t.Context(), "", now))
	if len(list) != 1 || list[0].Link != nil {
		t.Fatalf("after the sweep %+v", list)
	}

	// One that no longer asks is removed; one just seen stays.
	if err := repo.Touch(t.Context(), s.ID, later, time.Minute); err != nil {
		t.Fatal(err)
	}

	registerScreen(t, repo, "ABC-235")

	if err := repo.Sweep(t.Context(), now, later.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}

	if list := must[[]domain.Screen](t)(repo.List(t.Context(), "", now)); len(list) != 1 || list[0].ID != s.ID {
		t.Errorf("after removing stale screens %+v", list)
	}
}

// TestScreenUnaudited is a cache's: its audit log is the cloud's.
func TestScreenUnaudited(t *testing.T) {
	t.Parallel()

	pool := newPool(t)
	addUsers(t, pool, userAdmin)

	repo := postgres.NewScreenRepository(pool, false)
	s := registerScreen(t, repo, "ABC-234")
	now := time.Now()

	must[domain.Screen](t)(repo.Update(asActor(t, userAdmin), s.ID, now, func(*domain.ScreenLink) (*domain.ScreenLink, error) {
		return &domain.ScreenLink{LinkedAt: now, ExpiresAt: now.Add(time.Hour), LinkedBy: userAdmin}, nil
	}))

	var n int
	if err := pool.QueryRow(t.Context(), `SELECT count(*) FROM audit_log WHERE entity_type = 'screens'`).Scan(&n); err != nil || n != 0 {
		t.Errorf("%d audit entries (%v), want none", n, err)
	}
}
