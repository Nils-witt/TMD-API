// Package addressdir is the outbound adapter to an address-serv address
// directory (streets and house numbers), which suggests addresses while
// one is typed in. Every request carries the configured bearer token.
package addressdir

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

var _ usecase.AddressDirectory = (*Client)(nil)

// requestTimeout bounds one lookup; suggestions arriving later than this
// are of no use while typing.
const requestTimeout = 5 * time.Second

// maxResponseBytes bounds the answers read.
const maxResponseBytes = 8 << 20

// maxStreetsForNumbers bounds the streets of the same name whose house
// numbers are listed.
const maxStreetsForNumbers = 5

// maxGeoObjects bounds the geo objects whose street and house number are
// looked up, as each distinct one costs a request.
const maxGeoObjects = 50

// Client is an address directory client.
type Client struct {
	base  *url.URL
	token string
	http  *http.Client
}

// New returns a client of the directory at rawURL, e.g.
// https://address.example.org, authenticating with token. Plain http is
// accepted for loopback hosts only, so the token never travels in the
// clear.
func New(rawURL, token string) (*Client, error) {
	u, err := url.Parse(strings.TrimSuffix(rawURL, "/"))
	if err != nil {
		return nil, fmt.Errorf("parse address directory URL: %w", err)
	}

	switch {
	case u.Scheme == "https" && u.Host != "":
	case u.Scheme == "http" && isLoopback(u.Hostname()):
	default:
		return nil, fmt.Errorf("address directory URL %q: want https://host[:port] (http only for loopback hosts)", rawURL)
	}

	if token == "" {
		return nil, errors.New("address directory token is empty")
	}

	return &Client{base: u, token: token, http: &http.Client{Timeout: requestTimeout}}, nil
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}

	ip := net.ParseIP(host)

	return ip != nil && ip.IsLoopback()
}

// streetJSON is a street as the directory answers it.
type streetJSON struct {
	ID        string  `json:"id"`
	Name      string  `json:"name"`
	District  string  `json:"district"`
	City      string  `json:"city"`
	Country   string  `json:"country"`
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
}

// houseNumberJSON is a house number as the directory answers it.
type houseNumberJSON struct {
	Number         int     `json:"number"`
	NumberAddition *string `json:"numberAddition"`
	Postcode       string  `json:"postcode"`
	Latitude       float64 `json:"latitude"`
	Longitude      float64 `json:"longitude"`
}

// text is the number with its addition, e.g. "12a".
func (n houseNumberJSON) text() string {
	s := strconv.Itoa(n.Number)
	if n.NumberAddition != nil {
		s += strings.TrimSpace(*n.NumberAddition)
	}

	return s
}

// nearbyJSON is a house number near a coordinate as the directory answers
// it.
type nearbyJSON struct {
	HouseNumber    houseNumberJSON `json:"houseNumber"`
	Street         streetJSON      `json:"street"`
	DistanceMeters float64         `json:"distanceMeters"`
}

// nearbyGeoObjectJSON is a geo object near a coordinate as the directory
// answers it, with its street and, if it has one, its house number.
type nearbyGeoObjectJSON struct {
	GeoObject      geoObjectJSON    `json:"geoObject"`
	Street         streetJSON       `json:"street"`
	HouseNumber    *houseNumberJSON `json:"houseNumber"`
	DistanceMeters float64          `json:"distanceMeters"`
}

// reverseJSON is the directory's answer to a reverse lookup.
type reverseJSON struct {
	HouseNumbers []nearbyJSON          `json:"houseNumbers"`
	GeoObjects   []nearbyGeoObjectJSON `json:"geoObjects"`
}

// geoObjectJSON is a geo object as the directory answers it.
type geoObjectJSON struct {
	Name          string  `json:"name"`
	Group         string  `json:"group"`
	StreetID      string  `json:"streetId"`
	HouseNumberID *string `json:"houseNumberId"`
	Latitude      float64 `json:"latitude"`
	Longitude     float64 `json:"longitude"`
}

type districtJSON struct {
	Name string `json:"name"`
	City string `json:"city"`
}

// Streets implements usecase.AddressDirectory.
func (c *Client) Streets(ctx context.Context, q usecase.AddressQuery) ([]domain.StreetSuggestion, error) {
	streets, err := c.streets(ctx, q.Name, q)
	if err != nil {
		return nil, err
	}

	out := make([]domain.StreetSuggestion, len(streets))
	for i, s := range streets {
		out[i] = domain.StreetSuggestion{
			Name: s.Name, District: s.District, City: s.City, Country: s.Country,
			Coordinates: domain.Coordinates{Lat: s.Latitude, Lon: s.Longitude},
		}
	}

	return out, nil
}

// HouseNumbers implements usecase.AddressDirectory. The directory lists
// house numbers by street ID, so the streets named q.Street are looked up
// first; its street filter of house numbers matches substrings and would
// mix in the numbers of longer street names.
func (c *Client) HouseNumbers(ctx context.Context, q usecase.AddressQuery) ([]domain.HouseNumberSuggestion, error) {
	streets, err := c.streets(ctx, q.Street, q)
	if err != nil {
		return nil, err
	}

	var out []domain.HouseNumberSuggestion

	matched := 0

	for _, s := range streets {
		if !strings.EqualFold(s.Name, q.Street) {
			continue
		}

		if matched++; matched > maxStreetsForNumbers {
			break
		}

		var numbers []houseNumberJSON
		if err := c.get(ctx, "/api/house-numbers", url.Values{"streetId": {s.ID}}, &numbers); err != nil {
			return nil, err
		}

		for _, n := range numbers {
			out = append(out, domain.HouseNumberSuggestion{
				Number: n.text(), Postcode: n.Postcode,
				Coordinates: domain.Coordinates{Lat: n.Latitude, Lon: n.Longitude},
			})
		}
	}

	return out, nil
}

// Cities implements usecase.AddressDirectory.
func (c *Client) Cities(ctx context.Context, q usecase.AddressQuery) ([]string, error) {
	var out []string
	if err := c.get(ctx, "/api/cities", params("name", q.Name), &out); err != nil {
		return nil, err
	}

	return out, nil
}

// Districts implements usecase.AddressDirectory.
func (c *Client) Districts(ctx context.Context, q usecase.AddressQuery) ([]domain.DistrictSuggestion, error) {
	var districts []districtJSON
	if err := c.get(ctx, "/api/districts", params("name", q.Name, "city", q.City), &districts); err != nil {
		return nil, err
	}

	out := make([]domain.DistrictSuggestion, len(districts))
	for i, d := range districts {
		out[i] = domain.DistrictSuggestion{Name: d.Name, City: d.City}
	}

	return out, nil
}

// Reverse implements usecase.AddressDirectory.
func (c *Client) Reverse(ctx context.Context, at domain.Coordinates, limit int) (domain.ReverseResult, error) {
	q := url.Values{
		"lat":   {strconv.FormatFloat(at.Lat, 'f', -1, 64)},
		"lon":   {strconv.FormatFloat(at.Lon, 'f', -1, 64)},
		"limit": {strconv.Itoa(limit)},
	}

	var found reverseJSON
	if err := c.get(ctx, "/api/reverse", q, &found); err != nil {
		return domain.ReverseResult{}, err
	}

	out := domain.ReverseResult{
		Addresses:  make([]domain.ReverseAddress, len(found.HouseNumbers)),
		GeoObjects: make([]domain.ReverseGeoObject, len(found.GeoObjects)),
	}

	for i, n := range found.HouseNumbers {
		out.Addresses[i] = domain.ReverseAddress{
			Street: n.Street.Name, HouseNumber: n.HouseNumber.text(), Postcode: n.HouseNumber.Postcode,
			District: n.Street.District, City: n.Street.City, Country: n.Street.Country,
			Coordinates:    domain.Coordinates{Lat: n.HouseNumber.Latitude, Lon: n.HouseNumber.Longitude},
			DistanceMeters: n.DistanceMeters,
		}
	}

	for i, g := range found.GeoObjects {
		o := domain.GeoObjectSuggestion{
			Name: g.GeoObject.Name, Group: g.GeoObject.Group,
			Street: g.Street.Name, District: g.Street.District, City: g.Street.City, Country: g.Street.Country,
			Coordinates: domain.Coordinates{Lat: g.GeoObject.Latitude, Lon: g.GeoObject.Longitude},
		}
		if g.HouseNumber != nil {
			o.HouseNumber, o.Postcode = g.HouseNumber.text(), g.HouseNumber.Postcode
		}

		out.GeoObjects[i] = domain.ReverseGeoObject{GeoObjectSuggestion: o, DistanceMeters: g.DistanceMeters}
	}

	return out, nil
}

// GeoObjects implements usecase.AddressDirectory. The directory names an
// object's street and house number by ID only, so each distinct one is
// fetched to answer the address.
func (c *Client) GeoObjects(ctx context.Context, q usecase.AddressQuery) ([]domain.GeoObjectSuggestion, error) {
	var objects []geoObjectJSON
	if err := c.get(ctx, "/api/geo-objects", params("name", q.Name), &objects); err != nil {
		return nil, err
	}

	streets := map[string]streetJSON{}
	numbers := map[string]*houseNumberJSON{}

	var out []domain.GeoObjectSuggestion

	for _, o := range objects[:min(len(objects), maxGeoObjects)] {
		s, ok := streets[o.StreetID]
		if !ok {
			if err := c.get(ctx, "/api/streets/"+url.PathEscape(o.StreetID), nil, &s); err != nil {
				return nil, err
			}

			streets[o.StreetID] = s
		}

		if !matches(s.City, q.City) || !matches(s.District, q.District) {
			continue
		}

		g := domain.GeoObjectSuggestion{
			Name: o.Name, Group: o.Group,
			Street: s.Name, District: s.District, City: s.City, Country: s.Country,
			Coordinates: domain.Coordinates{Lat: o.Latitude, Lon: o.Longitude},
		}

		if o.HouseNumberID != nil {
			n, ok := numbers[*o.HouseNumberID]
			if !ok {
				// The object is still worth suggesting with its street only.
				var found houseNumberJSON
				if err := c.get(ctx, "/api/house-numbers/"+url.PathEscape(*o.HouseNumberID), nil, &found); err == nil {
					n = &found
				}

				numbers[*o.HouseNumberID] = n
			}

			if n != nil {
				g.HouseNumber, g.Postcode = n.text(), n.Postcode
			}
		}

		out = append(out, g)
	}

	return out, nil
}

// matches reports whether have is want, ignoring case; an empty want
// matches anything.
func matches(have, want string) bool {
	return want == "" || strings.EqualFold(have, want)
}

// streets lists the streets whose name contains name, in q's city and
// district.
func (c *Client) streets(ctx context.Context, name string, q usecase.AddressQuery) ([]streetJSON, error) {
	var out []streetJSON
	if err := c.get(ctx, "/api/streets", params("name", name, "city", q.City, "district", q.District), &out); err != nil {
		return nil, err
	}

	return out, nil
}

// params returns the query of the non-empty values of key-value pairs.
func params(kv ...string) url.Values {
	v := url.Values{}

	for i := 0; i+1 < len(kv); i += 2 {
		if kv[i+1] != "" {
			v.Set(kv[i], kv[i+1])
		}
	}

	return v
}

// StatusError is a non-2xx answer of the directory.
type StatusError struct {
	Status  int
	Message string
}

func (e *StatusError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("address directory answered %d", e.Status)
	}

	return fmt.Sprintf("address directory answered %d: %s", e.Status, e.Message)
}

func (c *Client) get(ctx context.Context, path string, query url.Values, out any) error {
	u := c.base.JoinPath(path)
	u.RawQuery = query.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}

	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("request %s: %w", path, err)
	}
	defer func() { _ = resp.Body.Close() }()

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return fmt.Errorf("read answer: %w", err)
	}

	if resp.StatusCode/100 != 2 {
		var msg struct {
			Error string `json:"error"`
		}

		_ = json.Unmarshal(data, &msg)

		return &StatusError{Status: resp.StatusCode, Message: msg.Error}
	}

	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("decode answer of %s: %w", path, err)
	}

	return nil
}

var _ usecase.HealthChecker = (*Client)(nil)

// Ping implements usecase.HealthChecker: GET /healthz, which also checks the
// token.
func (c *Client) Ping(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.base.JoinPath("healthz").String(), nil)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}

	req.Header.Set("Authorization", "Bearer "+c.token)

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("address directory health check: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxResponseBytes))

	if resp.StatusCode/100 != 2 {
		return &usecase.ServiceStatusError{Status: resp.StatusCode}
	}

	return nil
}
