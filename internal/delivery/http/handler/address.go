package handler

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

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

func answer[T, R any](
	c *gin.Context,
	list func(context.Context, usecase.AddressQuery) ([]T, error),
	toResponse func(T) R,
) {
	found, err := list(c.Request.Context(), usecase.AddressQuery{
		Name: c.Query("name"), Street: c.Query("street"), City: c.Query("city"), District: c.Query("district"),
	})
	switch {
	case errors.Is(err, usecase.ErrAddressLookupFailed):
		// The cause, which may name the directory, stays in the log.
		slog.WarnContext(c.Request.Context(), "address lookup failed", "error", err)
		problem.Write(c, http.StatusBadGateway, usecase.ErrAddressLookupFailed.Error())
		return
	case err != nil:
		internalError(c, err)
		return
	}
	out := make([]R, len(found))
	for i, v := range found {
		out[i] = toResponse(v)
	}
	c.JSON(http.StatusOK, out)
}
