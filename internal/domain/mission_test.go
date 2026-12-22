package domain_test

import (
	"errors"
	"slices"
	"testing"

	"nilswitt.dev/tmd-api/internal/domain"
)

func TestApplyTagChanges(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name              string
		tags, add, remove []string
		want              []string
	}{
		{"none", nil, nil, nil, []string{}},
		{"add sorts and dedupes", []string{"b"}, []string{"a", "b", "a"}, nil, []string{"a", "b"}},
		{"remove", []string{"a", "b"}, nil, []string{"a", "x"}, []string{"b"}},
		{"add wins", []string{"a"}, []string{"a", "c"}, []string{"a", "c"}, []string{"a", "c"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			orig := slices.Clone(tc.tags)
			if got := domain.ApplyTagChanges(tc.tags, tc.add, tc.remove); !slices.Equal(got, tc.want) {
				t.Errorf("got %q, want %q", got, tc.want)
			}

			if !slices.Equal(tc.tags, orig) {
				t.Errorf("input modified: %q", tc.tags)
			}
		})
	}
}

func TestCheckStatusChange(t *testing.T) {
	t.Parallel()

	tests := []struct {
		from, to domain.MissionStatus
		want     error
	}{
		{domain.MissionDraft, domain.MissionDraft, nil},
		{domain.MissionDraft, domain.MissionClosed, nil},
		{domain.MissionOpen, domain.MissionDone, nil},
		{domain.MissionDone, domain.MissionInProgress, nil},
		{domain.MissionOpen, domain.MissionDraft, domain.ErrConflict},
		{domain.MissionClosed, domain.MissionOpen, domain.ErrMissionClosed},
		{domain.MissionClosed, domain.MissionClosed, domain.ErrMissionClosed},
		{domain.MissionOpen, "bogus", domain.ErrInvalid},
	}
	for _, tc := range tests {
		err := domain.CheckStatusChange(tc.from, tc.to)
		if (tc.want == nil) != (err == nil) || (tc.want != nil && !errors.Is(err, tc.want)) {
			t.Errorf("%s -> %s: %v, want %v", tc.from, tc.to, err, tc.want)
		}
	}
}

func TestMissionMissingFields(t *testing.T) {
	t.Parallel()

	full := domain.Address{
		Street: "Main St", HouseNumber: "1", City: "Bonn", District: "Centre", ObjectName: "Town hall",
		Coordinates: &domain.Coordinates{},
	}
	all := domain.MissionFields()

	tests := []struct {
		name     string
		mission  domain.Mission
		required []domain.MissionField
		want     []domain.MissionField
	}{
		{"nothing required", domain.Mission{}, nil, nil},
		{"empty mission lacks every field", domain.Mission{}, all, all},
		{"filled mission", domain.Mission{TypeID: "t", Callee: "Bob", CalleePhone: "1", Address: full, Destination: full}, all, nil},
		{
			"blank text is missing",
			domain.Mission{Callee: " \t", CalleePhone: "1"},
			[]domain.MissionField{domain.MissionFieldCallee, domain.MissionFieldCalleePhone},
			[]domain.MissionField{domain.MissionFieldCallee},
		},
		{
			"the destination does not stand in for the address",
			domain.Mission{Destination: full},
			[]domain.MissionField{domain.MissionFieldAddressCity, domain.MissionFieldAddressCoordinates, domain.MissionFieldDestinationCity},
			[]domain.MissionField{domain.MissionFieldAddressCity, domain.MissionFieldAddressCoordinates},
		},
		{"unknown field is ignored", domain.Mission{}, []domain.MissionField{"later"}, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := tc.mission.MissingFields(tc.required); !slices.Equal(got, tc.want) {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}
