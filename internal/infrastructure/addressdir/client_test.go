package addressdir_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/addressdir"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

const (
	token    = "asv_test"
	addrCity = "Bonn"
)

func TestNew_URLs(t *testing.T) {
	t.Parallel()

	for raw, ok := range map[string]bool{
		"https://address.example.org":  true,
		"https://address.example.org/": true,
		"http://127.0.0.1:8080":        true,
		"http://localhost:8080":        true,
		"http://address.example.org":   false,
		"ftp://address":                false,
		"address.example.org":          false,
	} {
		if _, err := addressdir.New(raw, token); ok != (err == nil) {
			t.Errorf("New(%q) error = %v, want ok=%t", raw, err, ok)
		}
	}

	if _, err := addressdir.New("https://address.example.org", ""); err == nil {
		t.Error("New() without a token succeeded")
	}
}

// fakeDirectory answers like address-serv, holding "Hauptstraße" in Bonn
// (two numbers) and "Alte Hauptstraße" in Bonn (one number). It rejects
// requests without the token.
func fakeDirectory(t *testing.T) *addressdir.Client {
	t.Helper()

	const (
		main = "db94a625-aa11-4c37-b9ff-9706e792e7dd"
		old  = "094d22c5-9ec0-4917-b2b2-b82a5a89523d"
	)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/streets", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("name") != "hauptstraße" || r.URL.Query().Get("city") != addrCity || r.URL.Query().Has("district") {
			t.Errorf("streets query = %v", r.URL.Query())
		}

		_, _ = w.Write([]byte(`[
			{"id":"` + old + `","name":"Alte Hauptstraße","district":"Beuel","city":"Bonn","country":"Germany","latitude":50.7,"longitude":7.1},
			{"id":"` + main + `","name":"Hauptstraße","district":"Beuel","city":"Bonn","country":"Germany","latitude":50.8,"longitude":7.2}
		]`))
	})
	mux.HandleFunc("GET /api/house-numbers", func(w http.ResponseWriter, r *http.Request) {
		if id := r.URL.Query().Get("streetId"); id != main {
			t.Errorf("house numbers of street %s listed, want only %s", id, main)
		}

		_, _ = w.Write([]byte(`[
			{"id":"x","streetId":"` + main + `","number":12,"numberAddition":"a","postcode":"53225","latitude":50.81,"longitude":7.21},
			{"id":"y","streetId":"` + main + `","number":3,"numberAddition":null,"postcode":"53225","latitude":50.82,"longitude":7.22}
		]`))
	})
	mux.HandleFunc("GET /api/cities", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode([]string{addrCity})
	})
	mux.HandleFunc("GET /api/districts", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("city") != addrCity {
			t.Errorf("districts query = %v", r.URL.Query())
		}

		_, _ = w.Write([]byte(`[{"name":"Beuel","city":"Bonn"}]`))
	})

	mux.HandleFunc("GET /api/reverse", func(w http.ResponseWriter, r *http.Request) {
		if q := r.URL.Query(); q.Get("lat") != "50.7341" || q.Get("lon") != "7.0982" || q.Get("limit") != "1" {
			t.Errorf("reverse query = %v", q)
		}

		_, _ = w.Write([]byte(`{"houseNumbers":[{
			"houseNumber":{"id":"x","streetId":"` + main + `","number":12,"numberAddition":"a","postcode":"53225","latitude":50.7342,"longitude":7.0983},
			"street":{"id":"` + main + `","name":"Hauptstraße","district":"Beuel","city":"Bonn","country":"Germany","latitude":50.8,"longitude":7.2},
			"distanceMeters":12.4
		}],"geoObjects":[{
			"geoObject":{"id":"g1","name":"Hydrant 12","group":"hydrants","streetId":"` + main + `","houseNumberId":"x","latitude":50.7341,"longitude":7.0982},
			"street":{"id":"` + main + `","name":"Hauptstraße","district":"Beuel","city":"Bonn","country":"Germany","latitude":50.8,"longitude":7.2},
			"houseNumber":{"id":"x","streetId":"` + main + `","number":12,"numberAddition":"a","postcode":"53225","latitude":50.7342,"longitude":7.0983},
			"distanceMeters":0
		},{
			"geoObject":{"id":"g2","name":"Hydrant Alt","group":"hydrants","streetId":"` + main + `","houseNumberId":null,"latitude":50.7343,"longitude":7.0984},
			"street":{"id":"` + main + `","name":"Hauptstraße","district":"Beuel","city":"Bonn","country":"Germany","latitude":50.8,"longitude":7.2},
			"distanceMeters":25.1
		}]}`))
	})

	mux.HandleFunc("GET /api/geo-objects", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("name") != "hyd" {
			t.Errorf("geo objects query = %v", r.URL.Query())
		}

		_, _ = w.Write([]byte(`[
			{"id":"g1","name":"Hydrant 12","group":"hydrants","streetId":"` + main + `","houseNumberId":"x","latitude":50.9,"longitude":7.3},
			{"id":"g2","name":"Hydrant Alt","group":"hydrants","streetId":"` + old + `","houseNumberId":null,"latitude":50.6,"longitude":7.0},
			{"id":"g3","name":"Hydrant Gone","group":"hydrants","streetId":"` + main + `","houseNumberId":"gone","latitude":50.5,"longitude":7.4}
		]`))
	})
	mux.HandleFunc("GET /api/streets/{id}", func(w http.ResponseWriter, r *http.Request) {
		name, district := "Hauptstraße", "Beuel"
		if r.PathValue("id") == old {
			name, district = "Alte Hauptstraße", "Mitte"
		}

		_, _ = w.Write([]byte(`{"id":"` + r.PathValue("id") + `","name":"` + name + `","district":"` + district + `","city":"Bonn","country":"Germany","latitude":50.8,"longitude":7.2}`))
	})
	mux.HandleFunc("GET /api/house-numbers/{id}", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("id") != "x" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not found"}`))

			return
		}

		_, _ = w.Write([]byte(`{"id":"x","streetId":"` + main + `","number":12,"numberAddition":"a","postcode":"53225","latitude":50.81,"longitude":7.21}`))
	})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":"missing token"}`))

			return
		}

		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)

	c, err := addressdir.New(srv.URL, token)
	if err != nil {
		t.Fatal(err)
	}

	return c
}

func TestClient_Streets(t *testing.T) {
	t.Parallel()

	got, err := fakeDirectory(t).Streets(t.Context(), usecase.AddressQuery{Name: "hauptstraße", City: addrCity})
	if err != nil || len(got) != 2 {
		t.Fatalf("Streets() = %v, %v", got, err)
	}

	if s := got[1]; s.Name != "Hauptstraße" || s.District != "Beuel" || s.Country != "Germany" || s.Coordinates.Lat != 50.8 || s.Coordinates.Lon != 7.2 {
		t.Errorf("Streets()[1] = %+v", s)
	}
}

func TestClient_HouseNumbersOfExactStreet(t *testing.T) {
	t.Parallel()

	got, err := fakeDirectory(t).HouseNumbers(t.Context(), usecase.AddressQuery{Street: "hauptstraße", City: addrCity})
	if err != nil {
		t.Fatal(err)
	}

	var numbers []string
	for _, n := range got {
		numbers = append(numbers, n.Number+"/"+n.Postcode)
	}

	if want := []string{"12a/53225", "3/53225"}; !slices.Equal(numbers, want) {
		t.Errorf("HouseNumbers() = %v, want %v", numbers, want)
	}

	if got[0].Coordinates.Lat != 50.81 {
		t.Errorf("HouseNumbers()[0] = %+v", got[0])
	}
}

func TestClient_CitiesAndDistricts(t *testing.T) {
	t.Parallel()

	c := fakeDirectory(t)

	if cities, err := c.Cities(t.Context(), usecase.AddressQuery{Name: "bo"}); err != nil || !slices.Equal(cities, []string{addrCity}) {
		t.Errorf("Cities() = %v, %v", cities, err)
	}

	if d, err := c.Districts(t.Context(), usecase.AddressQuery{City: addrCity}); err != nil || len(d) != 1 || d[0].Name != "Beuel" || d[0].City != addrCity {
		t.Errorf("Districts() = %v, %v", d, err)
	}
}

func TestClient_Reverse(t *testing.T) {
	t.Parallel()

	got, err := fakeDirectory(t).Reverse(t.Context(), domain.Coordinates{Lat: 50.7341, Lon: 7.0982}, 1)
	if err != nil {
		t.Fatal(err)
	}

	wantAddresses := []domain.ReverseAddress{{
		Street: "Hauptstraße", HouseNumber: "12a", Postcode: "53225", District: "Beuel", City: addrCity, Country: "Germany",
		Coordinates: domain.Coordinates{Lat: 50.7342, Lon: 7.0983}, DistanceMeters: 12.4,
	}}
	if !slices.Equal(got.Addresses, wantAddresses) {
		t.Errorf("Reverse() addresses = %+v, want %+v", got.Addresses, wantAddresses)
	}

	wantObjects := []domain.ReverseGeoObject{
		{GeoObjectSuggestion: domain.GeoObjectSuggestion{
			Name: "Hydrant 12", Group: "hydrants", Street: "Hauptstraße", HouseNumber: "12a", Postcode: "53225",
			District: "Beuel", City: addrCity, Country: "Germany", Coordinates: domain.Coordinates{Lat: 50.7341, Lon: 7.0982},
		}},
		{GeoObjectSuggestion: domain.GeoObjectSuggestion{
			Name: "Hydrant Alt", Group: "hydrants", Street: "Hauptstraße",
			District: "Beuel", City: addrCity, Country: "Germany", Coordinates: domain.Coordinates{Lat: 50.7343, Lon: 7.0984},
		}, DistanceMeters: 25.1},
	}
	if !slices.Equal(got.GeoObjects, wantObjects) {
		t.Errorf("Reverse() geo objects = %+v, want %+v", got.GeoObjects, wantObjects)
	}
}

func TestClient_GeoObjectsWithAddress(t *testing.T) {
	t.Parallel()

	c := fakeDirectory(t)

	got, err := c.GeoObjects(t.Context(), usecase.AddressQuery{Name: "hyd"})
	if err != nil {
		t.Fatal(err)
	}

	want := []domain.GeoObjectSuggestion{
		{
			Name: "Hydrant 12", Group: "hydrants", Street: "Hauptstraße", HouseNumber: "12a", Postcode: "53225",
			District: "Beuel", City: addrCity, Country: "Germany", Coordinates: domain.Coordinates{Lat: 50.9, Lon: 7.3},
		},
		{
			Name: "Hydrant Alt", Group: "hydrants", Street: "Alte Hauptstraße",
			District: "Mitte", City: addrCity, Country: "Germany", Coordinates: domain.Coordinates{Lat: 50.6, Lon: 7.0},
		},
		{
			Name: "Hydrant Gone", Group: "hydrants", Street: "Hauptstraße",
			District: "Beuel", City: addrCity, Country: "Germany", Coordinates: domain.Coordinates{Lat: 50.5, Lon: 7.4},
		},
	}
	if !slices.Equal(got, want) {
		t.Errorf("GeoObjects() = %+v, want %+v", got, want)
	}

	inBeuel, err := c.GeoObjects(t.Context(), usecase.AddressQuery{Name: "hyd", City: "bonn", District: "beuel"})
	if err != nil || len(inBeuel) != 2 || inBeuel[0].Name != "Hydrant 12" || inBeuel[1].Name != "Hydrant Gone" {
		t.Errorf("GeoObjects() in Beuel = %+v, %v", inBeuel, err)
	}
}

func TestClient_StatusError(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"invalid token"}`))
	}))
	t.Cleanup(srv.Close)

	c, err := addressdir.New(srv.URL, "asv_wrong")
	if err != nil {
		t.Fatal(err)
	}

	var se *addressdir.StatusError
	if _, err := c.Cities(t.Context(), usecase.AddressQuery{}); !errors.As(err, &se) || se.Status != http.StatusUnauthorized || se.Message != "invalid token" {
		t.Errorf("Cities() error = %v, want a 401 StatusError", err)
	}
}
