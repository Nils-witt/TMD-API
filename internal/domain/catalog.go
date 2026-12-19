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

// MaxScopeDepth is how many levels of scopes the tree may have: a top-level
// scope is at depth 1, its sub scopes at 2. The implicit Global scope is not
// a level.
const MaxScopeDepth = 5

// ScopeType is what a mission scope is used for.
type ScopeType string

const (
	// ScopeTypeTesting scopes are for trying the system out.
	ScopeTypeTesting ScopeType = "testing"
	// ScopeTypeTraining scopes are for exercises.
	ScopeTypeTraining ScopeType = "training"
	// ScopeTypeProduction scopes are for real deployments; the default.
	ScopeTypeProduction ScopeType = "production"
)

// Valid reports whether t is one of the scope types.
func (t ScopeType) Valid() bool {
	switch t {
	case ScopeTypeTesting, ScopeTypeTraining, ScopeTypeProduction:
		return true
	default:
		return false
	}
}

// CatalogEntry is an entry of a name-only catalog: a MissionTypeGroup (e.g.
// "Fire"), a LogbookType (e.g. "Radio") or a FileType (e.g. "Image"). Names
// are unique case-insensitively among the active entries of a catalog.
type CatalogEntry struct {
	ID   string
	Name string
	// ChatEnabled turns the chat on in a scope (CatalogScopes only).
	ChatEnabled bool
	// Type is what a scope is used for (CatalogScopes only); empty for the
	// other catalogs.
	Type ScopeType
	// ParentID is the scope a sub scope sits below (CatalogScopes only);
	// empty for a top-level scope. A sub scope has its parent's type.
	ParentID string
	Meta
}

// ScopeType is the type of the scope e; rows stored before scopes had one
// count as production, as on create.
func (e CatalogEntry) ScopeType() ScopeType {
	if e.Type.Valid() {
		return e.Type
	}

	return ScopeTypeProduction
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
