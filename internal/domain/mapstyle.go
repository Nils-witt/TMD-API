package domain

// MapStyle is a basemap the SPA's map widgets can show: a MapLibre style JSON
// at URL, an absolute https URL the browser loads it from. Names are unique
// case-insensitively among the active styles; at most one is the default,
// which a map widget shows unless it names another.
type MapStyle struct {
	ID        string
	Name      string
	URL       string
	IsDefault bool
	Meta
}
