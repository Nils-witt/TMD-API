package domain

// StreetSuggestion is a street of an address directory, offered while an
// address is typed in. Suggestions only help fill in an address: a mission's
// address may hold any street, listed or not.
type StreetSuggestion struct {
	Name        string
	District    string
	City        string
	Country     string
	Coordinates Coordinates
}

// HouseNumberSuggestion is a house number of a street of an address
// directory. Number holds the number with its addition, e.g. "12a".
type HouseNumberSuggestion struct {
	Number      string
	Postcode    string
	Coordinates Coordinates
}

// DistrictSuggestion is a district of a city of an address directory.
type DistrictSuggestion struct {
	Name string
	City string
}

// ReverseAddress is the house number of an address directory nearest to a
// coordinate, with its street. HouseNumber holds the number with its
// addition, e.g. "12a"; Coordinates are the house number's.
type ReverseAddress struct {
	Street         string
	HouseNumber    string
	Postcode       string
	District       string
	City           string
	Country        string
	Coordinates    Coordinates
	DistanceMeters float64
}

// ReverseGeoObject is a geo object of an address directory near a
// coordinate, with its address; DistanceMeters is measured to the object's
// own position.
type ReverseGeoObject struct {
	GeoObjectSuggestion
	DistanceMeters float64
}

// ReverseResult is what an address directory holds near a coordinate: its
// nearest house numbers and, independently, its nearest geo objects, each
// nearest first.
type ReverseResult struct {
	Addresses  []ReverseAddress
	GeoObjects []ReverseGeoObject
}

// GeoObjectSuggestion is a named object of an address directory (a hydrant,
// a building, a meeting point), with the address of its street and house
// number. HouseNumber and Postcode are empty for an object on a street
// without a number; Coordinates are the object's own position.
type GeoObjectSuggestion struct {
	Name        string
	Group       string
	Street      string
	HouseNumber string
	Postcode    string
	District    string
	City        string
	Country     string
	Coordinates Coordinates
}
