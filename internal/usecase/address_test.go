package usecase_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

const addrCity = "Bonn"

// fakeDirectory answers from fixed lists and records the last query.
type fakeDirectory struct {
	streets   []domain.StreetSuggestion
	numbers   []domain.HouseNumberSuggestion
	cities    []string
	districts []domain.DistrictSuggestion
	err       error
	query     *usecase.AddressQuery
}

func (f *fakeDirectory) Streets(_ context.Context, q usecase.AddressQuery) ([]domain.StreetSuggestion, error) {
	f.query = &q

	return slices.Clone(f.streets), f.err
}

func (f *fakeDirectory) HouseNumbers(_ context.Context, q usecase.AddressQuery) ([]domain.HouseNumberSuggestion, error) {
	f.query = &q

	return slices.Clone(f.numbers), f.err
}

func (f *fakeDirectory) Cities(_ context.Context, q usecase.AddressQuery) ([]string, error) {
	f.query = &q

	return slices.Clone(f.cities), f.err
}

func (f *fakeDirectory) Districts(_ context.Context, q usecase.AddressQuery) ([]domain.DistrictSuggestion, error) {
	f.query = &q

	return slices.Clone(f.districts), f.err
}

func TestAddressLookup_StreetsPrefixFirst(t *testing.T) {
	t.Parallel()

	dir := &fakeDirectory{streets: []domain.StreetSuggestion{
		{Name: "Alte Hauptstraße", City: addrCity},
		{Name: "Hauptstraße", City: "Köln"},
		{Name: "hauptstraße", City: addrCity},
	}}

	got, err := usecase.NewAddressLookupService(dir).Streets(t.Context(), usecase.AddressQuery{Name: " haupt ", City: " " + addrCity + " "})
	if err != nil {
		t.Fatal(err)
	}

	var names []string
	for _, s := range got {
		names = append(names, s.Name+"/"+s.City)
	}

	want := []string{"hauptstraße/Bonn", "Hauptstraße/Köln", "Alte Hauptstraße/Bonn"}
	if !slices.Equal(names, want) {
		t.Errorf("Streets() = %v, want %v", names, want)
	}

	if dir.query.Name != "haupt" || dir.query.City != addrCity {
		t.Errorf("directory query = %+v, want trimmed", dir.query)
	}
}

func TestAddressLookup_ShortStreetQueryAsksNothing(t *testing.T) {
	t.Parallel()

	dir := &fakeDirectory{streets: []domain.StreetSuggestion{{Name: "A"}}}

	got, err := usecase.NewAddressLookupService(dir).Streets(t.Context(), usecase.AddressQuery{Name: "a"})
	if err != nil || len(got) != 0 || got == nil || dir.query != nil {
		t.Errorf("Streets(%q) = %v, %v; directory asked: %v", "a", got, err, dir.query != nil)
	}
}

func TestAddressLookup_HouseNumbersInNumericOrder(t *testing.T) {
	t.Parallel()

	dir := &fakeDirectory{numbers: []domain.HouseNumberSuggestion{
		{Number: "10"}, {Number: "2b"}, {Number: "2"}, {Number: "2a"}, {Number: "2A"}, {Number: "1"},
	}}
	svc := usecase.NewAddressLookupService(dir)

	got, err := svc.HouseNumbers(t.Context(), usecase.AddressQuery{Street: "Hauptstraße"})
	if err != nil {
		t.Fatal(err)
	}

	var numbers []string
	for _, n := range got {
		numbers = append(numbers, n.Number)
	}

	if want := []string{"1", "2", "2a", "2b", "10"}; !slices.Equal(numbers, want) {
		t.Errorf("HouseNumbers() = %v, want %v", numbers, want)
	}

	dir.query = nil
	if got, err := svc.HouseNumbers(t.Context(), usecase.AddressQuery{Street: " "}); err != nil || len(got) != 0 || dir.query != nil {
		t.Errorf("HouseNumbers() without a street = %v, %v; directory asked: %v", got, err, dir.query != nil)
	}
}

func TestAddressLookup_CitiesAndDistricts(t *testing.T) {
	t.Parallel()

	dir := &fakeDirectory{
		cities:    []string{"Königswinter", addrCity, "Bad Honnef"},
		districts: []domain.DistrictSuggestion{{Name: "Oberkassel", City: addrCity}, {Name: "Beuel", City: addrCity}},
	}
	svc := usecase.NewAddressLookupService(dir)

	cities, err := svc.Cities(t.Context(), usecase.AddressQuery{Name: "bo"})
	if err != nil || !slices.Equal(cities, []string{addrCity, "Bad Honnef", "Königswinter"}) {
		t.Errorf("Cities() = %v, %v", cities, err)
	}

	districts, err := svc.Districts(t.Context(), usecase.AddressQuery{})
	if err != nil || len(districts) != 2 || districts[0].Name != "Beuel" {
		t.Errorf("Districts() = %v, %v", districts, err)
	}
}

func TestAddressLookup_DirectoryErrors(t *testing.T) {
	t.Parallel()

	cause := errors.New("connection refused")
	svc := usecase.NewAddressLookupService(&fakeDirectory{err: cause})

	if _, err := svc.Cities(t.Context(), usecase.AddressQuery{}); !errors.Is(err, usecase.ErrAddressLookupFailed) || !errors.Is(err, cause) {
		t.Errorf("Cities() error = %v, want ErrAddressLookupFailed wrapping the cause", err)
	}
}
