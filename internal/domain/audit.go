package domain

import "time"

// Audit actions.
const (
	AuditCreate = "create"
	AuditUpdate = "update"
	AuditDelete = "delete"
	// AuditIntermediateReport records that an intermediate report of a
	// mission was made; nothing else records it.
	AuditIntermediateReport = "intermediate_report"
)

// EntityType names the kind of an audited entity. It is the entity's table
// name, as the audit log records it.
type EntityType string

// Entity types the application acts on by type: those that start workflows,
// and those it writes audit entries for itself.
const (
	EntityMissions        EntityType = "missions"
	EntityTasks           EntityType = "tasks"
	EntityMissionUnits    EntityType = "mission_units"
	EntityPatientMissions EntityType = "patient_missions"
	// EntityAPITokens and EntityMCPTokens are tmd-kit's static tokens, whose
	// tables have no audit trigger.
	EntityAPITokens EntityType = "api_tokens"
	EntityMCPTokens EntityType = "mcp_tokens"
)

// AuditEntry is one recorded change of an entity.
type AuditEntry struct {
	ID         string
	OccurredAt time.Time
	// Actor is the username the change is attributed to.
	Actor string
	// EntityType is the table of the changed entity (e.g. "users").
	EntityType EntityType
	EntityID   string
	// Action is one of AuditCreate, AuditUpdate, AuditDelete,
	// AuditIntermediateReport.
	Action string
	// Changes maps each changed field to its old and new value.
	Changes map[string]FieldChange
	// FunctionID and Function are the user function of the session the
	// change was made in (ID and name at the time), ScopeID and Scope its
	// mission scope; "system" for the application itself, empty without a
	// session.
	FunctionID string
	Function   string
	ScopeID    string
	Scope      string
}

// FieldChange is the old and new value of a changed field. Values are
// JSON-decoded (nil, bool, float64, string, []any or map[string]any).
type FieldChange struct {
	Old any `json:"old"`
	New any `json:"new"`
}

// AuditFilter selects audit entries. Empty fields do not filter. Entries are
// returned newest first.
type AuditFilter struct {
	EntityType EntityType
	EntityID   string
	Actor      string
	// Before, if set, only returns entries with an ID lower than this one
	// (keyset pagination; IDs are time-ordered UUIDv7s).
	Before string
	// Limit is the maximum number of entries to return.
	Limit int
}
