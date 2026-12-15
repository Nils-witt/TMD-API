package domain

import "math"

// earthRadiusM is the mean Earth radius (IUGG), in meters.
const earthRadiusM = 6_371_008.8

// DistanceM returns the great-circle distance between a and b in meters,
// by the haversine formula on a spherical Earth. Its error against the
// WGS 84 ellipsoid stays below 0.5 %, well within what choosing the nearest
// unit needs.
func DistanceM(a, b Coordinates) float64 {
	lat1, lat2 := a.Lat*math.Pi/180, b.Lat*math.Pi/180
	dLat := lat2 - lat1
	dLon := (b.Lon - a.Lon) * math.Pi / 180

	h := math.Pow(math.Sin(dLat/2), 2) + math.Cos(lat1)*math.Cos(lat2)*math.Pow(math.Sin(dLon/2), 2)

	return 2 * earthRadiusM * math.Asin(math.Sqrt(min(1, h)))
}
