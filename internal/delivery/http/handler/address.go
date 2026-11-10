package handler

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/delivery/http/problem"
	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// AddressLookup suggests addresses from an address directory.
type AddressLookup interface {
	Streets(ctx context.Context, q usecase.AddressQuery) ([]domain.StreetSuggestion, error)
	HouseNumbers(ctx context.Context, q usecase.AddressQuery) ([]domain.HouseNumberSuggestion, error)
	Cities(ctx context.Context, q usecase.AddressQuery) ([]string, error)
	Districts(ctx context.Context, q usecase.AddressQuery) ([]domain.DistrictSuggestion, error)
	Reverse(ctx context.Context, c domain.Coordinates, limit int) (domain.ReverseResult, error)
	GeoObjects(ctx context.Context, q usecase.AddressQuery) ([]domain.GeoObjectSuggestion, error)
}

// StreetSuggestionResponse is a street of GET /api/v1/address/streets.
type StreetSuggestionResponse struct {
	Name      string  `json:"name"`
	District  string  `json:"district"`
	City      string  `json:"city"`
	Country   string  `json:"country"`
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
}

// HouseNumberSuggestionResponse is a house number of GET
// /api/v1/address/house-numbers.
type HouseNumberSuggestionResponse struct {
	Number    string  `json:"number"` // with its addition, e.g. "12a"
	Postcode  string  `json:"postcode"`
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
}

// DistrictSuggestionResponse is a district of GET /api/v1/address/districts.
type DistrictSuggestionResponse struct {
	Name string `json:"name"`
	City string `json:"city"`
}

// ReverseResponse is the answer of GET /api/v1/address/reverse: the nearest
// address and the nearest geo object, each as a list of at most one.
type ReverseResponse struct {
	Addresses  []ReverseAddressResponse   `json:"addresses"`
	GeoObjects []ReverseGeoObjectResponse `json:"geo_objects"`
}

// ReverseGeoObjectResponse is a geo object of GET /api/v1/address/reverse;
// distance_meters is measured to the object's own position.
type ReverseGeoObjectResponse struct {
	GeoObjectSuggestionResponse
	DistanceMeters float64 `json:"distance_meters"`
}

// ReverseAddressResponse is an address of GET /api/v1/address/reverse.
type ReverseAddressResponse struct {
	Street         string  `json:"street"`
	HouseNumber    string  `json:"house_number"`
	Postcode       string  `json:"postcode"`
	District       string  `json:"district"`
	City           string  `json:"city"`
	Country        string  `json:"country"`
	Latitude       float64 `json:"latitude"`
	Longitude      float64 `json:"longitude"`
	DistanceMeters float64 `json:"distance_meters"`
}

// GeoObjectSuggestionResponse is a geo object of GET
// /api/v1/address/geo-objects, with its address; latitude and longitude are
// the object's own position.
type GeoObjectSuggestionResponse struct {
	Name        string  `json:"name"`
	Group       string  `json:"group"`
	Street      string  `json:"street"`
	HouseNumber string  `json:"house_number"` // with its addition, e.g. "12a"; may be empty
	Postcode    string  `json:"postcode"`
	District    string  `json:"district"`
	City        string  `json:"city"`
	Country     string  `json:"country"`
	Latitude    float64 `json:"latitude"`
	Longitude   float64 `json:"longitude"`
}

// AddressHandler serves the /api/v1/address routes. Each takes the text
// typed as ?name= (?street= for house numbers) and what is filled in already
// as ?city= and ?district=, and answers a plain JSON array.
type AddressHandler struct {
	lookup AddressLookup
}

// NewAddressHandler creates an AddressHandler.
func NewAddressHandler(lookup AddressLookup) *AddressHandler {
	return &AddressHandler{lookup: lookup}
}

// Streets suggests streets.
func (h *AddressHandler) Streets(c *gin.Context) {
	answer(c, h.lookup.Streets, func(s domain.StreetSuggestion) StreetSuggestionResponse {
		return StreetSuggestionResponse{
			Name: s.Name, District: s.District, City: s.City, Country: s.Country,
			Latitude: s.Coordinates.Lat, Longitude: s.Coordinates.Lon,
		}
	})
}

// HouseNumbers suggests the house numbers of a street.
func (h *AddressHandler) HouseNumbers(c *gin.Context) {
	answer(c, h.lookup.HouseNumbers, func(n domain.HouseNumberSuggestion) HouseNumberSuggestionResponse {
		return HouseNumberSuggestionResponse{
			Number: n.Number, Postcode: n.Postcode,
			Latitude: n.Coordinates.Lat, Longitude: n.Coordinates.Lon,
		}
	})
}

// Cities suggests cities.
func (h *AddressHandler) Cities(c *gin.Context) {
	answer(c, h.lookup.Cities, func(s string) string { return s })
}

// Districts suggests districts.
func (h *AddressHandler) Districts(c *gin.Context) {
	answer(c, h.lookup.Districts, func(d domain.DistrictSuggestion) DistrictSuggestionResponse {
		return DistrictSuggestionResponse{Name: d.Name, City: d.City}
	})
}

// GeoObjects suggests named objects (hydrants, buildings, …) with their
// address.
func (h *AddressHandler) GeoObjects(c *gin.Context) {
	answer(c, h.lookup.GeoObjects, geoObjectResponse)
}

func geoObjectResponse(g domain.GeoObjectSuggestion) GeoObjectSuggestionResponse {
	return GeoObjectSuggestionResponse{
		Name: g.Name, Group: g.Group, Street: g.Street, HouseNumber: g.HouseNumber, Postcode: g.Postcode,
		District: g.District, City: g.City, Country: g.Country,
		Latitude: g.Coordinates.Lat, Longitude: g.Coordinates.Lon,
	}
}

// Reverse finds the addresses and the geo objects nearest to ?lat= and
// ?lon=, at most ?limit= (default 1) of each.
func (h *AddressHandler) Reverse(c *gin.Context) {
	lat, errLat := strconv.ParseFloat(c.Query("lat"), 64)
	lon, errLon := strconv.ParseFloat(c.Query("lon"), 64)
	if errLat != nil || errLon != nil {
		problem.Write(c, http.StatusBadRequest, "lat and lon must be numbers")
		return
	}
	limit := 1
	if v := c.Query("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			problem.Write(c, http.StatusBadRequest, "limit must be an integer")
			return
		}
		limit = n
	}
	found, err := h.lookup.Reverse(c.Request.Context(), domain.Coordinates{Lat: lat, Lon: lon}, limit)
	if errors.Is(err, domain.ErrInvalid) {
		problem.Write(c, http.StatusBadRequest, err.Error())
		return
	}
	if lookupFailed(c, err) {
		return
	}
	c.JSON(http.StatusOK, ReverseResponse{
		Addresses: mapped(found.Addresses, func(a domain.ReverseAddress) ReverseAddressResponse {
			return ReverseAddressResponse{
				Street: a.Street, HouseNumber: a.HouseNumber, Postcode: a.Postcode,
				District: a.District, City: a.City, Country: a.Country,
				Latitude: a.Coordinates.Lat, Longitude: a.Coordinates.Lon, DistanceMeters: a.DistanceMeters,
			}
		}),
		GeoObjects: mapped(found.GeoObjects, func(g domain.ReverseGeoObject) ReverseGeoObjectResponse {
			return ReverseGeoObjectResponse{GeoObjectSuggestionResponse: geoObjectResponse(g.GeoObjectSuggestion), DistanceMeters: g.DistanceMeters}
		}),
	})
}

func answer[T, R any](
	c *gin.Context,
	list func(context.Context, usecase.AddressQuery) ([]T, error),
	toResponse func(T) R,
) {
	found, err := list(c.Request.Context(), usecase.AddressQuery{
		Name: c.Query("name"), Street: c.Query("street"), City: c.Query("city"), District: c.Query("district"),
	})
	respond(c, found, err, toResponse)
}

func respond[T, R any](c *gin.Context, found []T, err error, toResponse func(T) R) {
	if lookupFailed(c, err) {
		return
	}
	c.JSON(http.StatusOK, mapped(found, toResponse))
}

// lookupFailed answers err, if any, and reports whether it did.
func lookupFailed(c *gin.Context, err error) bool {
	switch {
	case errors.Is(err, usecase.ErrAddressLookupFailed):
		// The cause, which may name the directory, stays in the log.
		slog.WarnContext(c.Request.Context(), "address lookup failed", "error", err)
		problem.Write(c, http.StatusBadGateway, usecase.ErrAddressLookupFailed.Error())
		return true
	case err != nil:
		internalError(c, err)
		return true
	}
	return false
}

// mapped converts every element; nil becomes an empty list, so JSON answers [].
func mapped[T, R any](in []T, f func(T) R) []R {
	out := make([]R, len(in))
	for i, v := range in {
		out[i] = f(v)
	}
	return out
}
