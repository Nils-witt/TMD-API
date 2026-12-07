package postgres_test

import (
	"testing"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/postgres"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

type fakeUnits map[string]domain.Unit

func (f fakeUnits) Unit(id string) (domain.Unit, bool) {
	u, ok := f[id]
	return u, ok
}

func TestMissionUnits(t *testing.T) {
	t.Parallel()
	s := newServices(t)
	units := fakeUnits{
		"u1": {ID: "u1", Name: "RTW 1", CallSign: "Rotkreuz 83-1", Function: "83"},
		"u2": {ID: "u2", Name: "KTW 2"},
	}
	svc := usecase.NewMissionUnitService(postgres.NewMissionUnitRepository(s.pool), s.missionRepo, units)
	ctx := asActor(t, userAlice)
	a := must[domain.Mission](t)(s.missions.Create(ctx, domain.Mission{OccurredEvent: eventFire}))
	b := must[domain.Mission](t)(s.missions.Create(ctx, domain.Mission{OccurredEvent: "Flood"}))

	_, err := svc.Assign(ctx, a.ID, "unknown")
	wantErr(t, err, domain.ErrInvalidReference)
	_, err = svc.Assign(ctx, a.ID, "")
	wantErr(t, err, domain.ErrInvalid)

	mu := must[domain.MissionUnit](t)(svc.Assign(ctx, a.ID, "u1"))
	if mu.MissionID != a.ID || mu.UnitName != "RTW 1" || mu.UnitCallSign != "Rotkreuz 83-1" || mu.UnitFunction != "83" || mu.ReleasedAt != nil || mu.CreatedBy != userAlice {
		t.Fatalf("assigned %+v", mu)
	}

	_, err = svc.Assign(ctx, b.ID, "u1")
	wantErr(t, err, domain.ErrConflict)
	_, err = svc.Assign(ctx, a.ID, "u1")
	wantErr(t, err, domain.ErrConflict)
	// The index decides when the check passed, as in a race.
	_, err = postgres.NewMissionUnitRepository(s.pool).Create(ctx, domain.MissionUnit{MissionID: b.ID, UnitID: "u1"},
		func(domain.Mission) error { return nil })
	wantErr(t, err, domain.ErrConflict)

	active, _ := mustList[domain.MissionUnit](t)(svc.List(ctx, domain.MissionUnitFilter{Active: true}))
	if len(active) != 1 || active[0].ID != mu.ID {
		t.Errorf("active %+v", active)
	}

	_, _, err = svc.List(ctx, domain.MissionUnitFilter{})
	wantErr(t, err, usecase.ErrInvalidFilter)

	released := must[domain.MissionUnit](t)(svc.Release(asActor(t, userBob), mu.ID))
	if released.ReleasedAt == nil || released.ReleasedBy != userBob {
		t.Fatalf("released %+v", released)
	}

	_, err = svc.Release(ctx, mu.ID)
	wantErr(t, err, domain.ErrConflict)

	moved := must[domain.MissionUnit](t)(svc.Assign(ctx, b.ID, "u1"))
	must[domain.MissionUnit](t)(svc.Assign(ctx, b.ID, "u2"))

	history, _ := mustList[domain.MissionUnit](t)(svc.List(ctx, domain.MissionUnitFilter{MissionID: a.ID}))
	if len(history) != 1 || history[0].ReleasedAt == nil {
		t.Errorf("history of a %+v", history)
	}

	// Closing releases every unit of the mission, by the closer.
	must[domain.Mission](t)(s.missions.Update(asActor(t, userCarol), b.ID, usecase.MissionPatch{Status: usecase.Set(domain.MissionClosed)}))

	onB, _ := mustList[domain.MissionUnit](t)(svc.List(ctx, domain.MissionUnitFilter{MissionID: b.ID}))
	if len(onB) != 2 {
		t.Fatalf("units of b %+v", onB)
	}

	for _, u := range onB {
		if u.ReleasedAt == nil || u.ReleasedBy != userCarol {
			t.Errorf("not released on close: %+v", u)
		}
	}

	_, err = svc.Release(ctx, moved.ID)
	wantErr(t, err, domain.ErrMissionClosed)
	_, err = svc.Assign(ctx, b.ID, "u1")
	wantErr(t, err, domain.ErrMissionClosed)
	must[domain.MissionUnit](t)(svc.Assign(ctx, a.ID, "u1"))
}
