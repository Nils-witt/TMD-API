package postgres_test

import (
	"testing"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/postgres"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

func TestUnitScopes(t *testing.T) {
	t.Parallel()
	s := newServices(t)
	repo := postgres.NewUnitScopeRepository(s.pool)
	svc := usecase.NewUnitScopeService(repo, fakeUnits{"u1": {ID: "u1"}, "u2": {ID: "u2"}})
	ctx := asActor(t, userAlice)
	a := must[domain.CatalogEntry](t)(s.scopes.Create(ctx, "Festival"))
	b := must[domain.CatalogEntry](t)(s.scopes.Create(ctx, "Fair"))

	_, err := svc.Set(ctx, "unknown", a.ID)
	wantErr(t, err, domain.ErrNotFound)
	_, err = svc.Set(ctx, "u1", missingID)
	wantErr(t, err, domain.ErrInvalidReference)
	_, err = svc.Set(ctx, "u1", "not-a-uuid")
	wantErr(t, err, domain.ErrInvalid)

	first := must[domain.UnitScope](t)(svc.Set(ctx, "u1", a.ID))
	if first.UnitID != "u1" || first.ScopeID != a.ID || first.CreatedBy != userAlice {
		t.Fatalf("set %+v", first)
	}

	moved := must[domain.UnitScope](t)(svc.Set(asActor(t, userBob), "u1", b.ID))
	if moved.ID != first.ID || moved.ScopeID != b.ID || moved.UpdatedBy != userBob {
		t.Fatalf("moved %+v", moved)
	}

	must[domain.UnitScope](t)(svc.Set(ctx, "u2", a.ID))

	list, next := mustList[domain.UnitScope](t)(svc.List(ctx, domain.Page{}))
	if len(list) != 2 || next != "" {
		t.Fatalf("list %+v %q", list, next)
	}

	// Global deletes the row; Global again is no error.
	must[domain.UnitScope](t)(svc.Set(ctx, "u1", ""))
	must[domain.UnitScope](t)(svc.Set(ctx, "u1", ""))

	if err := repo.Clear(ctx, "u1"); err == nil {
		t.Error("clearing a Global unit succeeded")
	}
	// A unit the units server dropped can still be moved to Global.
	must[domain.UnitScope](t)(svc.Set(ctx, "gone", ""))

	// A deleted scope's units are no longer listed: they count as Global.
	if err := s.scopes.Delete(ctx, a.ID); err != nil {
		t.Fatal(err)
	}

	list, _ = mustList[domain.UnitScope](t)(svc.List(ctx, domain.Page{}))
	if len(list) != 0 {
		t.Errorf("after deleting the scope %+v", list)
	}

	_, err = svc.Set(ctx, "u2", a.ID)
	wantErr(t, err, domain.ErrInvalidReference)

	again := must[domain.UnitScope](t)(svc.Set(ctx, "u2", b.ID))
	if again.ScopeID != b.ID {
		t.Errorf("reassigned %+v", again)
	}
}
