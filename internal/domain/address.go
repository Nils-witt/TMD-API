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
