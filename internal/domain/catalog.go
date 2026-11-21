package domain

// CatalogKind identifies a catalog of named entries.
type CatalogKind string

// Catalogs whose entries consist of a unique name only.
const (
	CatalogMissionTypeGroups CatalogKind = "mission_type_groups"
	CatalogLogbookTypes      CatalogKind = "logbook_types"
	CatalogFileTypes         CatalogKind = "file_types"
	// CatalogScopes are mission scopes; a mission without one is in the
	// implicit Global scope.
	CatalogScopes CatalogKind = "scopes"
	// CatalogTransmissionWays are the ways a message was transmitted
	// besides the chat (e.g. "Tetra").
	CatalogTransmissionWays CatalogKind = "transmission_ways"
)

// CatalogEntry is an entry of a name-only catalog: a MissionTypeGroup (e.g.
// "Fire"), a LogbookType (e.g. "Radio") or a FileType (e.g. "Image"). Names
// are unique case-insensitively among the active entries of a catalog.
type CatalogEntry struct {
	ID   string
	Name string
	// ChatEnabled turns the chat on in a scope (CatalogScopes only).
	ChatEnabled bool
	Meta
}

// MissionType is a type of mission (e.g. "Traffic Accident") within a
// MissionTypeGroup. Names are unique case-insensitively among the active types
// of a group.
type MissionType struct {
	ID          string
	Name        string
	GroupID     string
	Description string
	// TransportRequest offers the type to UHS functions for requesting a
	// patient's transport.
	TransportRequest bool
	Meta
}
