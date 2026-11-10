package usecase

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// ErrAddressLookupFailed is returned when the address directory cannot be
// reached or answers with an error.
var ErrAddressLookupFailed = errors.New("the address directory is unavailable")

// AddressQuery narrows address suggestions. Name is the text typed into
// the field being suggested (street, city or district); the other fields
// hold what is already filled in. Empty fields do not filter.
type AddressQuery struct {
	Name     string
	Street   string
	City     string
	District string
}

// AddressDirectory is the port of an external address directory.
type AddressDirectory interface {
	// Streets lists the streets whose name contains q.Name, in q.City and
	// q.District when set.
	Streets(ctx context.Context, q AddressQuery) ([]domain.StreetSuggestion, error)
	// HouseNumbers lists the house numbers of the streets named q.Street
	// exactly, ignoring case, in q.City and q.District when set.
	HouseNumbers(ctx context.Context, q AddressQuery) ([]domain.HouseNumberSuggestion, error)
	// Cities lists the cities whose name contains q.Name.
	Cities(ctx context.Context, q AddressQuery) ([]string, error)
	// Districts lists the districts whose name contains q.Name, in q.City
	// when set.
	Districts(ctx context.Context, q AddressQuery) ([]domain.DistrictSuggestion, error)
	// Reverse lists the house numbers nearest to c and the geo objects
	// nearest to c, each nearest first and at most limit.
	Reverse(ctx context.Context, c domain.Coordinates, limit int) (domain.ReverseResult, error)
	// GeoObjects lists the geo objects whose name contains q.Name, on
	// streets in q.City and q.District when set.
	GeoObjects(ctx context.Context, q AddressQuery) ([]domain.GeoObjectSuggestion, error)
}

const (
	// minStreetQuery is the length of the shortest street name searched
	// for; shorter text would list most streets of the directory.
	minStreetQuery = 2
	// maxSuggestions bounds the streets, cities and districts suggested.
	maxSuggestions = 25
	// maxHouseNumbers bounds the house numbers suggested for a street.
	maxHouseNumbers = 500
)

// AddressLookupService suggests addresses from an address directory while
// one is typed in.
type AddressLookupService struct {
	dir AddressDirectory
}

// NewAddressLookupService returns a service suggesting from dir.
func NewAddressLookupService(dir AddressDirectory) *AddressLookupService {
	return &AddressLookupService{dir: dir}
}

func (q AddressQuery) trimmed() AddressQuery {
	return AddressQuery{
		Name:     strings.TrimSpace(q.Name),
		Street:   strings.TrimSpace(q.Street),
		City:     strings.TrimSpace(q.City),
		District: strings.TrimSpace(q.District),
	}
}

// Streets suggests streets for q, those whose name starts with q.Name
// first; none while q.Name is shorter than two characters.
func (s *AddressLookupService) Streets(ctx context.Context, q AddressQuery) ([]domain.StreetSuggestion, error) {
	q = q.trimmed()
	if len([]rune(q.Name)) < minStreetQuery {
		return []domain.StreetSuggestion{}, nil
	}

	streets, err := s.dir.Streets(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrAddressLookupFailed, err)
	}

	slices.SortStableFunc(streets, func(a, b domain.StreetSuggestion) int {
		return cmp.Or(
			byPrefix(a.Name, b.Name, q.Name),
			cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)),
			cmp.Compare(strings.ToLower(a.City), strings.ToLower(b.City)),
			cmp.Compare(strings.ToLower(a.District), strings.ToLower(b.District)),
		)
	})

	return capped(streets, maxSuggestions), nil
}

// HouseNumbers suggests the house numbers of the street q.Street, in
// numeric order; none without a street.
func (s *AddressLookupService) HouseNumbers(ctx context.Context, q AddressQuery) ([]domain.HouseNumberSuggestion, error) {
	q = q.trimmed()
	if q.Street == "" {
		return []domain.HouseNumberSuggestion{}, nil
	}

	numbers, err := s.dir.HouseNumbers(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrAddressLookupFailed, err)
	}

	slices.SortStableFunc(numbers, func(a, b domain.HouseNumberSuggestion) int {
		na, sa := splitHouseNumber(a.Number)
		nb, sb := splitHouseNumber(b.Number)

		return cmp.Or(cmp.Compare(na, nb), cmp.Compare(sa, sb))
	})

	// The same number can be listed for several streets of that name.
	numbers = slices.CompactFunc(numbers, func(a, b domain.HouseNumberSuggestion) bool {
		return strings.EqualFold(a.Number, b.Number)
	})

	return capped(numbers, maxHouseNumbers), nil
}

// Cities suggests cities for q, those whose name starts with q.Name
// first.
func (s *AddressLookupService) Cities(ctx context.Context, q AddressQuery) ([]string, error) {
	q = q.trimmed()

	cities, err := s.dir.Cities(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrAddressLookupFailed, err)
	}

	slices.SortStableFunc(cities, func(a, b string) int {
		return cmp.Or(byPrefix(a, b, q.Name), cmp.Compare(strings.ToLower(a), strings.ToLower(b)))
	})

	return capped(cities, maxSuggestions), nil
}

// Districts suggests districts for q, those whose name starts with q.Name
// first.
func (s *AddressLookupService) Districts(ctx context.Context, q AddressQuery) ([]domain.DistrictSuggestion, error) {
	q = q.trimmed()

	districts, err := s.dir.Districts(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrAddressLookupFailed, err)
	}

	slices.SortStableFunc(districts, func(a, b domain.DistrictSuggestion) int {
		return cmp.Or(
			byPrefix(a.Name, b.Name, q.Name),
			cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)),
			cmp.Compare(strings.ToLower(a.City), strings.ToLower(b.City)),
		)
	})

	return capped(districts, maxSuggestions), nil
}

// GeoObjects suggests geo objects for q, those whose name starts with
// q.Name first; none while q.Name is shorter than two characters.
func (s *AddressLookupService) GeoObjects(ctx context.Context, q AddressQuery) ([]domain.GeoObjectSuggestion, error) {
	q = q.trimmed()
	if len([]rune(q.Name)) < minStreetQuery {
		return []domain.GeoObjectSuggestion{}, nil
	}

	objects, err := s.dir.GeoObjects(ctx, q)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrAddressLookupFailed, err)
	}

	slices.SortStableFunc(objects, func(a, b domain.GeoObjectSuggestion) int {
		return cmp.Or(
			byPrefix(a.Name, b.Name, q.Name),
			cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)),
			cmp.Compare(strings.ToLower(a.City), strings.ToLower(b.City)),
		)
	})

	return capped(objects, maxSuggestions), nil
}

// MaxReverseLimit caps how many house numbers and geo objects Reverse lists.
const MaxReverseLimit = 20

// Reverse finds the house numbers and the geo objects nearest to c, each as
// a list of at most limit, nearest first, empty if the directory holds none.
// How near they must be to count as c's address or object is the caller's
// choice, so their distances are returned. Coordinates out of range or a
// limit outside 1..MaxReverseLimit yield an error wrapping domain.ErrInvalid.
func (s *AddressLookupService) Reverse(ctx context.Context, c domain.Coordinates, limit int) (domain.ReverseResult, error) {
	if math.IsNaN(c.Lat) || math.IsNaN(c.Lon) || c.Lat < -90 || c.Lat > 90 || c.Lon < -180 || c.Lon > 180 {
		return domain.ReverseResult{}, fmt.Errorf("%w: coordinates out of range", domain.ErrInvalid)
	}
	if limit < 1 || limit > MaxReverseLimit {
		return domain.ReverseResult{}, fmt.Errorf("%w: limit must be between 1 and %d", domain.ErrInvalid, MaxReverseLimit)
	}

	found, err := s.dir.Reverse(ctx, c, limit)
	if err != nil {
		return domain.ReverseResult{}, fmt.Errorf("%w: %w", ErrAddressLookupFailed, err)
	}

	return domain.ReverseResult{
		Addresses:  capped(found.Addresses, limit),
		GeoObjects: capped(found.GeoObjects, limit),
	}, nil
}

// byPrefix orders a before b if only a starts with prefix, ignoring case.
func byPrefix(a, b, prefix string) int {
	p := strings.ToLower(prefix)
	pa := strings.HasPrefix(strings.ToLower(a), p)
	pb := strings.HasPrefix(strings.ToLower(b), p)

	switch {
	case pa == pb:
		return 0
	case pa:
		return -1
	default:
		return 1
	}
}

// splitHouseNumber splits "12a" into 12 and "a"; a number without leading
// digits sorts last.
func splitHouseNumber(s string) (int, string) {
	end := strings.IndexFunc(s, func(r rune) bool { return r < '0' || r > '9' })
	if end < 0 {
		end = len(s)
	}

	n, err := strconv.Atoi(s[:end])
	if err != nil {
		return int(^uint(0) >> 1), strings.ToLower(s)
	}

	return n, strings.ToLower(strings.TrimSpace(s[end:]))
}

func capped[T any](s []T, n int) []T {
	if s == nil {
		return []T{}
	}

	return s[:min(len(s), n)]
}
