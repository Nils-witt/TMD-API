package usecase_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// memMissionSettings keeps the settings in memory; err fails every read.
type memMissionSettings struct {
	settings domain.MissionSettings
	err      error
}

func (r *memMissionSettings) Get(context.Context) (domain.MissionSettings, error) {
	return r.settings, r.err
}

func (r *memMissionSettings) Update(_ context.Context, fn func(*domain.MissionSettings) error) (domain.MissionSettings, error) {
	err := fn(&r.settings)
	return r.settings, err
}

// createdMissions records what is created; its other methods are not called.
type createdMissions struct {
	usecase.MissionRepository

	created []domain.Mission
}

func (r *createdMissions) Create(_ context.Context, m domain.Mission) (domain.Mission, error) {
	r.created = append(r.created, m)
	return m, nil
}

func TestMissionSettingsUpdate(t *testing.T) {
	t.Parallel()

	repo := &memMissionSettings{}
	svc := usecase.NewMissionSettingsService(repo)
	update := func(fields ...domain.MissionField) (domain.MissionSettings, error) {
		return svc.Update(t.Context(), usecase.MissionSettingsPatch{RequiredFields: usecase.Set(fields)})
	}

	got, err := update(domain.MissionFieldAddressCity, domain.MissionFieldType, domain.MissionFieldAddressCity)
	if err != nil {
		t.Fatal(err)
	}

	want := []domain.MissionField{domain.MissionFieldType, domain.MissionFieldAddressCity}
	if !slices.Equal(got.RequiredFields, want) {
		t.Errorf("got %q, want %q", got.RequiredFields, want)
	}

	if _, err := update("status"); !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("unknown field: got %v, want ErrInvalid", err)
	}

	if !slices.Equal(repo.settings.RequiredFields, want) {
		t.Errorf("a rejected update changed the settings to %q", repo.settings.RequiredFields)
	}

	if got, err = update(); err != nil || len(got.RequiredFields) != 0 {
		t.Errorf("clearing: got %q, %v", got.RequiredFields, err)
	}
}

func TestMissionCreateRequiredFields(t *testing.T) {
	t.Parallel()

	const event = "Storm damage"

	settings := &memMissionSettings{settings: domain.MissionSettings{
		RequiredFields: []domain.MissionField{domain.MissionFieldCallee, domain.MissionFieldAddressCity},
	}}
	repo := &createdMissions{}
	svc := usecase.NewMissionService(repo, nil, settings)
	ctx := inScope("", domain.PermissionMissionsEdit)

	_, err := svc.Create(ctx, domain.Mission{OccurredEvent: event})
	if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), "callee, address_city") {
		t.Errorf("got %v, want ErrInvalid naming both fields", err)
	}

	if _, err := svc.Create(ctx, domain.Mission{OccurredEvent: event, Callee: "Bob", Address: domain.Address{City: "Bonn"}}); err != nil {
		t.Errorf("complete mission: %v", err)
	}

	settings.err = errors.New("down")
	if _, err := svc.Create(ctx, domain.Mission{OccurredEvent: event, Callee: "Bob"}); !errors.Is(err, settings.err) {
		t.Errorf("got %v, want the settings' error", err)
	}

	if len(repo.created) != 1 {
		t.Errorf("created %d missions, want 1", len(repo.created))
	}
}
