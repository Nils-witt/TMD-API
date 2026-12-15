package domain_test

import (
	"math"
	"testing"

	"nilswitt.dev/tmd-api/internal/domain"
)

func TestDistanceM(t *testing.T) {
	t.Parallel()

	bonn := domain.Coordinates{Lat: 50.7374, Lon: 7.0982}
	cologne := domain.Coordinates{Lat: 50.9375, Lon: 6.9603}

	tests := []struct {
		name string
		a, b domain.Coordinates
		want float64
		tol  float64
	}{
		{"same point", bonn, bonn, 0, 1e-9},
		{"Bonn to Cologne", bonn, cologne, 24_310, 50},
		{"one degree of latitude", domain.Coordinates{Lat: 0, Lon: 0}, domain.Coordinates{Lat: 1, Lon: 0}, 111_195, 1},
		{"across the antimeridian", domain.Coordinates{Lat: 0, Lon: 179.5}, domain.Coordinates{Lat: 0, Lon: -179.5}, 111_195, 1},
		{"antipodes", domain.Coordinates{Lat: 0, Lon: 0}, domain.Coordinates{Lat: 0, Lon: 180}, math.Pi * 6_371_008.8, 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := domain.DistanceM(tt.a, tt.b)
			if math.Abs(got-tt.want) > tt.tol {
				t.Errorf("DistanceM = %.1f m, want %.1f ± %.1f", got, tt.want, tt.tol)
			}

			if back := domain.DistanceM(tt.b, tt.a); math.Abs(back-got) > 1e-6 {
				t.Errorf("not symmetric: %.3f vs %.3f", got, back)
			}
		})
	}
}
