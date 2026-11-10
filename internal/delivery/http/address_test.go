package http_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"testing"

	httpdelivery "github.com/nils-witt/universal-go-api/internal/delivery/http"
	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

const (
	addrCity     = "Bonn"
	addrDistrict = "Beuel"
)

// fakeAddressLookup answers every lookup with one suggestion, or err, and
// records the last query.
type fakeAddressLookup struct {
	err   error
	query usecase.AddressQuery
	at    domain.Coordinates
	limit int
}

func (f *fakeAddressLookup) Streets(_ context.Context, q usecase.AddressQuery) ([]domain.StreetSuggestion, error) {
	f.query = q
	return []domain.StreetSuggestion{{
		Name: "Hauptstraße", District: addrDistrict, City: addrCity, Country: "Germany",
		Coordinates: domain.Coordinates{Lat: 50.7, Lon: 7.1},
	}}, f.err
}

func (f *fakeAddressLookup) HouseNumbers(_ context.Context, q usecase.AddressQuery) ([]domain.HouseNumberSuggestion, error) {
	f.query = q
	return []domain.HouseNumberSuggestion{{Number: "12a", Postcode: "53225", Coordinates: domain.Coordinates{Lat: 50.8, Lon: 7.2}}}, f.err
}

func (f *fakeAddressLookup) Cities(_ context.Context, q usecase.AddressQuery) ([]string, error) {
	f.query = q
	return []string{addrCity}, f.err
}

func (f *fakeAddressLookup) Districts(_ context.Context, q usecase.AddressQuery) ([]domain.DistrictSuggestion, error) {
	f.query = q
	return []domain.DistrictSuggestion{{Name: addrDistrict, City: addrCity}}, f.err
}

func (f *fakeAddressLookup) Reverse(_ context.Context, c domain.Coordinates, limit int) (domain.ReverseResult, error) {
	f.at = c
	f.limit = limit
	if c.Lat > 90 || limit < 1 || limit > usecase.MaxReverseLimit {
		return domain.ReverseResult{}, fmt.Errorf("%w: coordinates out of range", domain.ErrInvalid)
	}
	return domain.ReverseResult{
		Addresses: []domain.ReverseAddress{{
			Street: "Hauptstraße", HouseNumber: "12a", Postcode: "53225", District: addrDistrict, City: addrCity, Country: "Germany",
			Coordinates: domain.Coordinates{Lat: 50.8, Lon: 7.2}, DistanceMeters: 12.5,
		}},
		GeoObjects: []domain.ReverseGeoObject{{GeoObjectSuggestion: domain.GeoObjectSuggestion{
			Name: "Hydrant 12", Group: "hydrants", Street: "Hauptstraße", District: addrDistrict, City: addrCity, Country: "Germany",
			Coordinates: domain.Coordinates{Lat: 50.9, Lon: 7.3},
		}, DistanceMeters: 3.5}},
	}, f.err
}

func (f *fakeAddressLookup) GeoObjects(_ context.Context, q usecase.AddressQuery) ([]domain.GeoObjectSuggestion, error) {
	f.query = q
	return []domain.GeoObjectSuggestion{{
		Name: "Hydrant 12", Group: "hydrants", Street: "Hauptstraße", HouseNumber: "12a", Postcode: "53225",
		District: addrDistrict, City: addrCity, Country: "Germany", Coordinates: domain.Coordinates{Lat: 50.9, Lon: 7.3},
	}}, f.err
}

func newAddressEnv(t *testing.T, lookup *fakeAddressLookup) testEnv {
	t.Helper()
	return newEnvWithAdminGroup(t, adminGroup, func(d *httpdelivery.Deps) {
		if lookup != nil {
			d.Address = lookup
		}
	})
}

func TestAddress_Suggestions(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		target    string
		wantQuery usecase.AddressQuery
		want      string
	}{
		{
			"/api/v1/address/streets?name=haupt&city=Bonn&district=Beuel",
			usecase.AddressQuery{Name: "haupt", City: addrCity, District: addrDistrict},
			`[{"name":"Hauptstraße","district":"Beuel","city":"Bonn","country":"Germany","latitude":50.7,"longitude":7.1}]`,
		},
		{
			"/api/v1/address/house-numbers?street=Hauptstra%C3%9Fe&city=Bonn",
			usecase.AddressQuery{Street: "Hauptstraße", City: addrCity},
			`[{"number":"12a","postcode":"53225","latitude":50.8,"longitude":7.2}]`,
		},
		{"/api/v1/address/cities?name=bo", usecase.AddressQuery{Name: "bo"}, `["Bonn"]`},
		{
			"/api/v1/address/districts?name=be&city=Bonn",
			usecase.AddressQuery{Name: "be", City: addrCity},
			`[{"name":"Beuel","city":"Bonn"}]`,
		},
		{
			"/api/v1/address/geo-objects?name=hyd&city=Bonn",
			usecase.AddressQuery{Name: "hyd", City: addrCity},
			`[{"name":"Hydrant 12","group":"hydrants","street":"Hauptstraße","house_number":"12a","postcode":"53225","district":"Beuel","city":"Bonn","country":"Germany","latitude":50.9,"longitude":7.3}]`,
		},
	} {
		t.Run(tc.target, func(t *testing.T) {
			t.Parallel()
			lookup := &fakeAddressLookup{}
			env := newAddressEnv(t, lookup)
			rec := env.get(tc.target, env.provider.Token(t, env.provider.Claims()))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200; body: %s", rec.Code, rec.Body)
			}
			var got, want any
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(tc.want), &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("body = %v, want %v", got, want)
			}
			if lookup.query != tc.wantQuery {
				t.Errorf("query = %+v, want %+v", lookup.query, tc.wantQuery)
			}
		})
	}
}

func TestAddress_Reverse(t *testing.T) {
	t.Parallel()
	lookup := &fakeAddressLookup{}
	env := newAddressEnv(t, lookup)
	token := env.provider.Token(t, env.provider.Claims())
	rec := env.get("/api/v1/address/reverse?lat=50.7341&lon=7.0982", token)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body: %s", rec.Code, rec.Body)
	}
	const want = `{"addresses":[{"street":"Hauptstraße","house_number":"12a","postcode":"53225","district":"Beuel","city":"Bonn","country":"Germany","latitude":50.8,"longitude":7.2,"distance_meters":12.5}],` +
		`"geo_objects":[{"name":"Hydrant 12","group":"hydrants","street":"Hauptstraße","house_number":"","postcode":"","district":"Beuel","city":"Bonn","country":"Germany","latitude":50.9,"longitude":7.3,"distance_meters":3.5}]}`
	if got := rec.Body.String(); got != want {
		t.Errorf("body = %s, want %s", got, want)
	}
	if lookup.at != (domain.Coordinates{Lat: 50.7341, Lon: 7.0982}) || lookup.limit != 1 {
		t.Errorf("looked up %+v, limit %d", lookup.at, lookup.limit)
	}
	if rec := env.get("/api/v1/address/reverse?lat=50.7&lon=7.1&limit=5", token); rec.Code != http.StatusOK || lookup.limit != 5 {
		t.Errorf("limit=5 = %d, limit %d", rec.Code, lookup.limit)
	}
	for _, target := range []string{
		"/api/v1/address/reverse?lat=50.7",
		"/api/v1/address/reverse?lat=x&lon=7",
		"/api/v1/address/reverse?lat=91&lon=7",
		"/api/v1/address/reverse?lat=50&lon=7&limit=x",
		"/api/v1/address/reverse?lat=50&lon=7&limit=0",
		"/api/v1/address/reverse?lat=50&lon=7&limit=21",
	} {
		if rec := env.get(target, token); rec.Code != http.StatusBadRequest {
			t.Errorf("%s = %d, want 400", target, rec.Code)
		}
	}
}

func TestAddress_NeedsAuthentication(t *testing.T) {
	t.Parallel()
	env := newAddressEnv(t, &fakeAddressLookup{})
	if rec := env.get("/api/v1/address/cities", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("cities without a token = %d, want 401", rec.Code)
	}
}

func TestAddress_DirectoryUnavailable(t *testing.T) {
	t.Parallel()
	env := newAddressEnv(t, &fakeAddressLookup{err: errors.Join(usecase.ErrAddressLookupFailed, errors.New("dial tcp: refused"))})
	rec := env.get("/api/v1/address/cities", env.provider.Token(t, env.provider.Claims()))
	if rec.Code != http.StatusBadGateway {
		t.Errorf("cities with the directory down = %d, want 502", rec.Code)
	}
}

func TestAddress_NotConfigured(t *testing.T) {
	t.Parallel()
	env := newAddressEnv(t, nil)
	rec := env.get("/api/v1/address/streets?name=haupt", env.provider.Token(t, env.provider.Claims()))
	if rec.Code != http.StatusNotFound {
		t.Errorf("streets without a directory = %d, want 404", rec.Code)
	}
}
