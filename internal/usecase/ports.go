// Package usecase contains the application's use cases and the ports
// (interfaces) they depend on. Infrastructure implements these ports.
package usecase

import (
	"context"
	"io"
	"time"

	"nilswitt.dev/tmd-api/internal/domain"
)

// EntityRepository is the shape of a repository persisting one kind of
// entity T. Update applies fn to the stored entity and saves the result.
type EntityRepository[T any] interface {
	List(ctx context.Context, p domain.Page) ([]T, error)
	Get(ctx context.Context, id string) (T, error)
	Create(ctx context.Context, e T) (T, error)
	Update(ctx context.Context, id string, fn func(*T) error) (T, error)
	Delete(ctx context.Context, id string) error
}

// TokenVerifier validates a raw bearer access token and returns the caller.
// Implementations must return an error wrapping domain.ErrUnauthenticated for
// any invalid token.
type TokenVerifier interface {
	Verify(ctx context.Context, rawToken string) (domain.Principal, error)
}

// UserRepository persists locally known users.
// Lookups of unknown (or soft-deleted) users must return an error wrapping
// domain.ErrUserNotFound. Writes are attributed to the actor in the context
// (domain.WithActor) and fail with domain.ErrNoActor without one.
type UserRepository interface {
	GetByUsername(ctx context.Context, username string) (domain.User, error)
	// GetByEmail returns the user with email, ignoring case. An enabled user
	// wins over disabled ones; several enabled ones fail with
	// domain.ErrUserAmbiguous.
	GetByEmail(ctx context.Context, email string) (domain.User, error)
	// GetByID returns the user with the UUID id.
	GetByID(ctx context.Context, id string) (domain.User, error)
	// GetByDirectoryID returns the user with the directory ID id, the
	// OIDC subject.
	GetByDirectoryID(ctx context.Context, id string) (domain.User, error)
	// Upsert inserts or updates u by DirectoryID, clears Disabled and returns
	// the user's ID. A username held by another user is moved to u. Upserting
	// a soft-deleted user fails with domain.ErrUserNotFound.
	Upsert(ctx context.Context, u domain.User) (id string, err error)
	// List returns all users ordered by username (users without a username
	// last).
	List(ctx context.Context) ([]domain.User, error)
	// Disable marks the user with the UUID id as disabled and, in the same
	// transaction, adds its event to the DisabledUserOutbox.
	Disable(ctx context.Context, id string) error
}

// DisabledUserOutbox holds the users UserRepository.Disable disabled whose
// event is not delivered yet (see DisabledUserRelay).
type DisabledUserOutbox interface {
	// Pending returns the events still to deliver, oldest first.
	Pending(ctx context.Context) ([]domain.DisabledUserEvent, error)
	// MarkRevoked records that the user's static tokens of e are revoked.
	MarkRevoked(ctx context.Context, e domain.DisabledUserEvent) error
	// Delete forgets the delivered e. Neither changes a later event of the
	// same user.
	Delete(ctx context.Context, e domain.DisabledUserEvent) error
}

// TokenRevoker revokes every static API and MCP token of an owner, an OIDC
// subject (tmd-kit tokens.Store). Revoking again changes nothing.
type TokenRevoker interface {
	RevokeOwner(ctx context.Context, owner string) (int64, error)
}

// UserEventPublisher tells the other services of disabled users (tmd-kit
// userbus.Bus on the tmd.users exchange).
type UserEventPublisher interface {
	// Connected reports whether the message broker is reachable.
	Connected() bool
	// PublishUserDisabled publishes that the user sub was disabled at.
	PublishUserDisabled(ctx context.Context, sub string, at time.Time) error
}

// UserDirectory is the authoritative source of users (LDAP). Returned users
// carry DirectoryID (not ID), and their groups carry DN (not ID).
// Lookups of unknown users must return an error wrapping domain.ErrUserNotFound.
type UserDirectory interface {
	FindByUsername(ctx context.Context, username string) (domain.User, error)
	// FindByEmail returns the user with email, or an error wrapping
	// domain.ErrUserAmbiguous if several have it.
	FindByEmail(ctx context.Context, email string) (domain.User, error)
	// FindByID returns the user with the directory identifier id.
	FindByID(ctx context.Context, id string) (domain.User, error)
}

// GroupRepository reads persisted groups and their memberships.
// Lookups of unknown groups must return an error wrapping
// domain.ErrGroupNotFound.
type GroupRepository interface {
	// List returns all groups with at least one member, ordered by name.
	List(ctx context.Context) ([]domain.Group, error)
	// Get returns the group with the UUID id.
	Get(ctx context.Context, id string) (domain.Group, error)
	// Members returns the users (enabled and disabled) in the group with the
	// UUID id, ordered by username. Their Groups field is not populated.
	// An unknown group yields an empty list.
	Members(ctx context.Context, id string) ([]domain.User, error)
}

// GroupPermissionRepository persists the permissions granted to groups.
// Writes are attributed to the actor in the context (domain.ErrNoActor
// without one).
type GroupPermissionRepository interface {
	// ForGroupNames returns the distinct permissions granted to the active
	// groups with these names (as in domain.Principal.Groups).
	ForGroupNames(ctx context.Context, names []string) ([]string, error)
	// ForGroup returns the permissions granted to the group with the UUID id,
	// sorted.
	ForGroup(ctx context.Context, groupID string) ([]string, error)
	// ReplaceForGroup makes perms the permissions of the group with the UUID
	// id, revoking the others.
	ReplaceForGroup(ctx context.Context, groupID string, perms []string) error
}

// AuditLogRepository reads the audit log.
type AuditLogRepository interface {
	// List returns the entries matching f, newest first, at most f.Limit.
	List(ctx context.Context, f domain.AuditFilter) ([]domain.AuditEntry, error)
}

// AuditRecorder records an event that changes no row, attributed to the actor
// of ctx (domain.ErrNoActor without one). ID, OccurredAt and Actor of e are
// ignored.
type AuditRecorder interface {
	Record(ctx context.Context, e domain.AuditEntry) error
}

// The repositories below share these rules. Lookups of unknown or deleted
// entities (including entities of a deleted mission) return an error wrapping
// domain.ErrNotFound. Lists return at most Page.Limit entities, newest first,
// older than Page.Before. Writes are attributed to the actor in the context.
// A taken unique name yields domain.ErrDuplicate. Setting a reference to an
// entity that is missing or deleted yields domain.ErrInvalidReference; a
// reference that is left unchanged is kept even if its target was deleted.
//
// Update methods lock the entity, pass its current state to fn and store the
// state fn leaves (unless fn fails). MissionGuard functions run on the owning
// mission, which stays locked against changes until the write commits.

// MissionGuard checks whether a mission permits a write to something it owns.
type MissionGuard func(m domain.Mission) error

// ScopeTypeReader reads what mission scopes are used for.
type ScopeTypeReader interface {
	// ScopeType returns the type of the scope id, deleted scopes included so
	// a mission still in one can be judged; an unknown id is
	// domain.ErrNotFound.
	ScopeType(ctx context.Context, id string) (domain.ScopeType, error)
}

// ScopeTreeReader reads the tree of mission scopes.
type ScopeTreeReader interface {
	// SubScopes returns the IDs of the scopes below the scope id at any
	// depth, deleted ones included; none for an unknown id.
	SubScopes(ctx context.Context, id string) ([]string, error)
}

// CatalogRepository persists the name-only catalogs. For scopes, Create and
// Update keep the tree valid: a new parent that is not active is
// domain.ErrInvalidReference; a parent of another type, one below the scope
// itself, or a tree deeper than domain.MaxScopeDepth is domain.ErrInvalid. An
// empty Type on Create takes the parent's. Delete of a scope with active sub
// scopes is domain.ErrConflict.
type CatalogRepository interface {
	List(ctx context.Context, kind domain.CatalogKind, p domain.Page) ([]domain.CatalogEntry, error)
	Get(ctx context.Context, kind domain.CatalogKind, id string) (domain.CatalogEntry, error)
	Create(ctx context.Context, kind domain.CatalogKind, e domain.CatalogEntry) (domain.CatalogEntry, error)
	Update(ctx context.Context, kind domain.CatalogKind, id string, fn func(*domain.CatalogEntry) error) (domain.CatalogEntry, error)
	Delete(ctx context.Context, kind domain.CatalogKind, id string) error
}

// MedicalCategoryRepository persists medical categories. Create fails with
// domain.ErrInvalidReference for an inactive parent; Update fails with it too,
// and with domain.ErrInvalid for a parent below the category itself. Delete
// fails with domain.ErrConflict while the category has active children.
type MedicalCategoryRepository interface {
	EntityRepository[domain.MedicalCategory]
}

// TextBlockRepository persists text blocks. Create fails with
// domain.ErrInvalidReference for an inactive logbook type, Update for a new
// one.
type TextBlockRepository interface {
	EntityRepository[domain.TextBlock]
}

// MessageRepository persists messages with their receivers.
type MessageRepository interface {
	// List returns a page of the messages matching f, newest first.
	List(ctx context.Context, f domain.MessageFilter) ([]domain.Message, error)
	Get(ctx context.Context, id string) (domain.Message, error)
	// Create stores m with its receivers in one transaction; an inactive
	// scope is domain.ErrInvalidReference.
	Create(ctx context.Context, m domain.Message) (domain.Message, error)
	// UpdateTags changes the tags of the message id as fn decides.
	UpdateTags(ctx context.Context, id string, fn func(*domain.Message) error) (domain.Message, error)
	// Acknowledge records that username acknowledged the message id for its
	// To receiver functionID, now. It fails with domain.ErrConflict if that
	// receiver acknowledged it already.
	Acknowledge(ctx context.Context, id, functionID, username string) (domain.Message, error)
}

// MessageTagRepository persists the message tags.
type MessageTagRepository interface {
	// List returns the global tags and those of scope (a scope's ID or
	// domain.MissionScopeGlobal), global first, each by name, with the
	// deleted ones if includeDeleted.
	List(ctx context.Context, scope string, includeDeleted bool) ([]domain.MessageTag, error)
	// Get returns the active tag id.
	Get(ctx context.Context, id string) (domain.MessageTag, error)
	Create(ctx context.Context, t domain.MessageTag) (domain.MessageTag, error)
	// Update changes the name and color of the tag id as fn decides.
	Update(ctx context.Context, id string, fn func(*domain.MessageTag) error) (domain.MessageTag, error)
	// Delete soft-deletes the tag id if check, given the tag, allows it.
	Delete(ctx context.Context, id string, check func(domain.MessageTag) error) error
}

// MessageSettingsRepository persists the message settings.
type MessageSettingsRepository interface {
	Get(ctx context.Context) (domain.MessageSettings, error)
	Update(ctx context.Context, fn func(*domain.MessageSettings) error) (domain.MessageSettings, error)
}

// MissionSettingsReader reads the mission settings.
type MissionSettingsReader interface {
	Get(ctx context.Context) (domain.MissionSettings, error)
}

// MissionSettingsRepository persists the mission settings.
type MissionSettingsRepository interface {
	MissionSettingsReader
	Update(ctx context.Context, fn func(*domain.MissionSettings) error) (domain.MissionSettings, error)
}

// MissionTypeRepository persists mission types. Delete also deletes the
// type's AAO rule with its items and own substitutions.
type MissionTypeRepository interface {
	EntityRepository[domain.MissionType]
}

// UnitTypeRepository persists the unit types of the AAO. Create and Update
// fail with domain.ErrDuplicate for a name or function code another active
// type has; Delete fails with domain.ErrConflict while an active rule item
// or substitution uses the type.
type UnitTypeRepository interface {
	EntityRepository[domain.UnitType]
	// All returns every active unit type.
	All(ctx context.Context) ([]domain.UnitType, error)
}

// AaoRuleRepository persists the AAO rules with their items. Create and
// Update fail with domain.ErrInvalidReference for an inactive mission type
// or a new item's inactive unit type, and with domain.ErrDuplicate for a
// mission type that has a rule already. Update keeps the IDs of items whose
// unit type stays. Delete also deletes the rule's items and own
// substitutions.
type AaoRuleRepository interface {
	EntityRepository[domain.AaoRule]
	// ForMissionType returns the active rule of the mission type, or
	// domain.ErrNotFound.
	ForMissionType(ctx context.Context, missionTypeID string) (domain.AaoRule, error)
}

// AaoSubstitutionRepository persists the AAO substitutions. Create and
// Update fail with domain.ErrInvalidReference for an inactive rule or unit
// type, and with domain.ErrDuplicate for a substitution that exists.
type AaoSubstitutionRepository interface {
	// List returns the active substitutions f selects, by rule (global
	// last), unit type, priority and ID.
	List(ctx context.Context, f domain.AaoSubstitutionFilter) ([]domain.AaoSubstitution, error)
	Get(ctx context.Context, id string) (domain.AaoSubstitution, error)
	Create(ctx context.Context, s domain.AaoSubstitution) (domain.AaoSubstitution, error)
	Update(ctx context.Context, id string, fn func(*domain.AaoSubstitution) error) (domain.AaoSubstitution, error)
	Delete(ctx context.Context, id string) error
}

// AaoSettingsRepository persists the AAO settings, a single record.
type AaoSettingsRepository interface {
	// Get returns the settings, the defaults if none are stored.
	Get(ctx context.Context) (domain.AaoSettings, error)
	// Update changes the settings as fn decides, creating the record on the
	// first change.
	Update(ctx context.Context, fn func(*domain.AaoSettings) error) (domain.AaoSettings, error)
}

// MissionRepository persists missions.
type MissionRepository interface {
	List(ctx context.Context, f domain.MissionFilter) ([]domain.Mission, error)
	// Search returns the page s.Page of the active missions matching s, in
	// s.Sort order, and the number of matches on all pages.
	Search(ctx context.Context, s domain.MissionSearch) ([]domain.Mission, int, error)
	Get(ctx context.Context, id string) (domain.Mission, error)
	Create(ctx context.Context, m domain.Mission) (domain.Mission, error)
	Update(ctx context.Context, id string, fn func(*domain.Mission) error) (domain.Mission, error)
	// Delete soft-deletes the mission if check, run on the locked mission,
	// returns nil.
	Delete(ctx context.Context, id string, check func(domain.Mission) error) error
}

// LogbookRepository persists log entries and their files.
type LogbookRepository interface {
	// CreateEntry stores e and its files (whose blobs must already be stored)
	// in one transaction. The files' MissionID and EntryID are set from e.
	CreateEntry(ctx context.Context, e domain.LogEntry, files []domain.LogFile, guard MissionGuard) (domain.LogEntry, []domain.LogFile, error)
	GetEntry(ctx context.Context, id string) (domain.LogEntry, error)
	ListEntries(ctx context.Context, f domain.LogFilter) ([]domain.LogEntry, error)
	// RevokeEntry revokes the active entry and its active files with r
	// (r.At is set by the repository).
	RevokeEntry(ctx context.Context, id string, r domain.Revocation, guard MissionGuard) (domain.LogEntry, error)
	GetFile(ctx context.Context, id string) (domain.LogFile, error)
	ListFiles(ctx context.Context, f domain.LogFilter) ([]domain.LogFile, error)
	// RevokeFile revokes the active file with r (r.At is set by the
	// repository).
	RevokeFile(ctx context.Context, id string, r domain.Revocation, guard MissionGuard) (domain.LogFile, error)
	// PinFile pins the active file for by, or unpins it when by is empty.
	PinFile(ctx context.Context, id, by string, guard MissionGuard) (domain.LogFile, error)
}

// MissionUnitRepository persists the assignments of units to missions.
type MissionUnitRepository interface {
	List(ctx context.Context, f domain.MissionUnitFilter) ([]domain.MissionUnit, error)
	Get(ctx context.Context, id string) (domain.MissionUnit, error)
	// ActiveForUnit returns the unit's current assignment, or
	// domain.ErrNotFound.
	ActiveForUnit(ctx context.Context, unitID string) (domain.MissionUnit, error)
	// ActiveOfMission returns the mission's current assignments.
	ActiveOfMission(ctx context.Context, missionID string) ([]domain.MissionUnit, error)
	// AssignedUnitIDs returns the units with a current assignment to any
	// mission.
	AssignedUnitIDs(ctx context.Context) ([]string, error)
	// Create inserts the assignment after guard approved its mission; it
	// fails with domain.ErrConflict while the unit is on a mission.
	Create(ctx context.Context, mu domain.MissionUnit, guard MissionGuard) (domain.MissionUnit, error)
	// Release releases the assignment for by after guard approved its
	// mission; domain.ErrConflict if it is released already.
	Release(ctx context.Context, id, by string, guard MissionGuard) (domain.MissionUnit, error)
}

// UnitScopeRepository persists the scopes of the units server's units.
type UnitScopeRepository interface {
	List(ctx context.Context, p domain.Page) ([]domain.UnitScope, error)
	// Set puts the unit into the scope, which must be active (else
	// domain.ErrInvalidReference).
	Set(ctx context.Context, unitID, scopeID string) (domain.UnitScope, error)
	// Clear moves the unit to the Global scope; domain.ErrNotFound if it is
	// there already.
	Clear(ctx context.Context, unitID string) error
	// Scopes returns the scope of every unit that has one; the others are
	// Global.
	Scopes(ctx context.Context) (map[string]string, error)
}

// TaskRepository persists tasks. Tasks are never deleted.
type TaskRepository interface {
	List(ctx context.Context, f domain.TaskFilter) ([]domain.Task, error)
	Get(ctx context.Context, id string) (domain.Task, error)
	Create(ctx context.Context, t domain.Task, guard MissionGuard) (domain.Task, error)
	Update(ctx context.Context, id string, fn func(*domain.Task) error, guard MissionGuard) (domain.Task, error)
	// ActionSecrets returns the secret values of the task's action, nil if
	// it has none.
	ActionSecrets(ctx context.Context, id string) (map[string]string, error)
}

// PatientCheck decides whether a write to the patient (as loaded and locked
// by the repository) may go ahead.
type PatientCheck func(p domain.Patient) error

// NewPatient is a patient to create: the patient, the missions it is linked
// to and the UHS it walked into, empty for none.
type NewPatient struct {
	Patient    domain.Patient
	MissionIDs []string
	UHSID      string
}

// PatientRepository persists patients and their links to missions. Every
// write locks the patient, has check approve it (except Create) and has
// guard approve each mission it adds or removes a link to; the links of
// deleted missions are left out.
type PatientRepository interface {
	List(ctx context.Context, f domain.PatientFilter) ([]domain.Patient, error)
	Get(ctx context.Context, id string) (domain.Patient, error)
	// Link returns the link with the UUID id, removed ones included.
	Link(ctx context.Context, id string) (domain.PatientMission, error)
	// Create inserts np.Patient linked to the missions np.MissionIDs (after
	// guard approved each) and, if np.UHSID is set, its first stay in that
	// UHS (after uhsGuard approved it).
	Create(ctx context.Context, np NewPatient, guard MissionGuard, uhsGuard UHSGuard) (domain.Patient, error)
	Update(ctx context.Context, id string, fn func(*domain.Patient) error, check PatientCheck) (domain.Patient, error)
	// Delete soft-deletes the patient and its links and ends its stay, all
	// with reason.
	Delete(ctx context.Context, id, reason string, check PatientCheck) error
	AddMission(ctx context.Context, id, missionID string, check PatientCheck, guard MissionGuard) (domain.Patient, error)
	// RemoveMission soft-deletes the link with reason.
	RemoveMission(ctx context.Context, id, missionID, reason string, check PatientCheck, guard MissionGuard) (domain.Patient, error)
	// AssignUHS ends the patient's current stay and starts one in the UHS
	// uhsID (locked and approved by guard); nothing changes if it is already
	// there.
	AssignUHS(ctx context.Context, id, uhsID string, check PatientCheck, guard UHSGuard) (domain.Patient, error)
	// ArriveUHS marks the patient as arrived in its current UHS; without one
	// it fails with domain.ErrNotFound. An arrived patient stays as it is.
	ArriveUHS(ctx context.Context, id string, check PatientCheck) (domain.Patient, error)
	// ReleaseUHS ends the patient's current stay; without one it fails with
	// domain.ErrNotFound.
	// The stay keeps reason.
	ReleaseUHS(ctx context.Context, id, reason string, check PatientCheck) (domain.Patient, error)
	// CheckoutUHS ends the patient's current stay as a checkout; without one
	// it fails with domain.ErrNotFound, while inbound with
	// domain.ErrConflict.
	CheckoutUHS(ctx context.Context, id string, check PatientCheck) (domain.Patient, error)
	// Stays returns the patient's stays, newest first.
	Stays(ctx context.Context, id string) ([]domain.PatientStay, error)
}

// TransportPlan is the use case's part of a transport request: given the
// locked patient, its current UHS, the mission type asked for and whether
// the patient has an open request, it approves the request and returns the
// mission to create and the text of its first log entry.
type TransportPlan func(p domain.Patient, u domain.UHS, t domain.MissionType, open bool) (domain.Mission, string, error)

// TransportRepository persists transport requests.
type TransportRepository interface {
	// Request locks the patient (approved by check), loads its current UHS
	// (domain.ErrConflict without one) and the active mission type typeID
	// (domain.ErrInvalidReference if missing) and, once plan approved them,
	// creates in one transaction the mission, the patient's link to it, its
	// log entry and the request.
	Request(ctx context.Context, patientID, typeID string, check PatientCheck, plan TransportPlan) (domain.TransportRequest, error)
	// Latest returns the patient's newest request, of the UHS uhsID if
	// set; domain.ErrNotFound without one. Requests whose mission was
	// deleted are left out.
	Latest(ctx context.Context, patientID, uhsID string) (domain.TransportRequest, error)
	// List returns the patient's requests, newest first, chosen as for
	// Latest; none is no error.
	List(ctx context.Context, patientID, uhsID string) ([]domain.TransportRequest, error)
	// UpdateDestination locks the mission missionID, has fn approve the
	// change with its request and patient, and writes the destination fn
	// leaves; domain.ErrNotFound if the mission is no request's.
	UpdateDestination(ctx context.Context, missionID string,
		fn func(r domain.TransportRequest, p domain.Patient, dst *domain.Address) error) (domain.TransportRequest, error)
}

// UHSGuard decides whether a patient may start a stay in the UHS (as loaded
// and locked by the repository).
type UHSGuard func(u domain.UHS) error

// UHSRepository persists the UHS and their user functions.
type UHSRepository interface {
	// List returns the UHS matching f, ordered by name.
	List(ctx context.Context, f domain.UHSFilter) ([]domain.UHS, error)
	Get(ctx context.Context, id string) (domain.UHS, error)
	// Create inserts u with its user function.
	Create(ctx context.Context, u domain.UHS) (domain.UHS, error)
	// Update changes the name and active flag through fn and renames the
	// function with it.
	Update(ctx context.Context, id string, fn func(*domain.UHS) error) (domain.UHS, error)
	// Delete soft-deletes the UHS and its function unless patients are in it
	// (domain.ErrConflict), and returns the function's ID.
	Delete(ctx context.Context, id string) (string, error)
	// Statistics counts the patients of the UHS matching f (only uhsID if
	// set) now and in [since, until), ordered by name.
	Statistics(ctx context.Context, f domain.UHSFilter, uhsID string, since, until time.Time) ([]domain.UHSStatistics, error)
}

// BlobStore stores file contents addressed by their SHA-256 digest.
type BlobStore interface {
	// Put stores the content read from r and returns its lowercase hex
	// SHA-256 digest and size. Storing existing content is a no-op.
	Put(ctx context.Context, r io.Reader) (digest string, size int64, err error)
	// Open returns the content with the digest, or an error wrapping
	// domain.ErrNotFound.
	Open(ctx context.Context, digest string) (io.ReadSeekCloser, error)
}

// MapStyleRepository persists the map styles. Create and Update clear the
// default of every other style when the stored style is the default.
type MapStyleRepository interface {
	EntityRepository[domain.MapStyle]
}

// WMTSLayerRepository persists the WMTS layers.
type WMTSLayerRepository interface {
	EntityRepository[domain.WMTSLayer]
}

// BackupInstanceRepository persists the go-backup-tool instances with their
// API tokens. List returns every active instance by name; Create stores token,
// Update replaces it unless token is nil. Tokens returns the token of each
// active instance by id.
type BackupInstanceRepository interface {
	List(ctx context.Context) ([]domain.BackupInstance, error)
	Get(ctx context.Context, id string) (domain.BackupInstance, error)
	Create(ctx context.Context, b domain.BackupInstance, token string) (domain.BackupInstance, error)
	Update(ctx context.Context, id string, fn func(*domain.BackupInstance) error, token *string) (domain.BackupInstance, error)
	Delete(ctx context.Context, id string) error
	Tokens(ctx context.Context) (map[string]string, error)
}

// InstanceRepository persists the instances of the stack. List returns every
// active one, the cloud first, then by name.
type InstanceRepository interface {
	List(ctx context.Context) ([]domain.Instance, error)
	Get(ctx context.Context, id string) (domain.Instance, error)
	GetByServerID(ctx context.Context, serverID string) (domain.Instance, error)
	Create(ctx context.Context, in domain.Instance) (domain.Instance, error)
	Update(ctx context.Context, id string, fn func(*domain.Instance) error) (domain.Instance, error)
	Delete(ctx context.Context, id string) error
}

// MapSettingsRepository persists the map settings, a single record.
type MapSettingsRepository interface {
	// Get returns the settings, the zero value if none are stored.
	Get(ctx context.Context) (domain.MapSettings, error)
	// Update changes the settings as fn decides, creating the record on the
	// first change.
	Update(ctx context.Context, fn func(*domain.MapSettings) error) (domain.MapSettings, error)
}

// ScopeMapSettingsRepository persists the mission scopes' map defaults and
// resolves them along the scope tree. scopeID is a scope's ID, never Global.
type ScopeMapSettingsRepository interface {
	// Get returns the scope's settings, resolved through its parents to the
	// map settings.
	Get(ctx context.Context, scopeID string) (domain.ScopeMapSettings, error)
	// Update changes the scope's own settings as fn decides and returns its
	// settings. Settings left with nothing of their own are removed. A scope
	// that is not active fails with domain.ErrInvalidReference.
	Update(ctx context.Context, scopeID string, fn func(*domain.ScopeMapDefaults) error) (domain.ScopeMapSettings, error)
}

// ServiceURLsRepository persists the service URLs, a single record.
type ServiceURLsRepository interface {
	// Get returns the URLs, all empty without a record.
	Get(ctx context.Context) (domain.ServiceURLs, error)
	// Update changes the URLs as fn decides, creating the record on the
	// first change.
	Update(ctx context.Context, fn func(*domain.ServiceURLs) error) (domain.ServiceURLs, error)
}

// LayoutRepository persists the dashboard layouts and the per-user
// preferences. Get returns deleted layouts as not found.
type LayoutRepository interface {
	// List returns a page of the layouts v sees, or of every layout if all.
	List(ctx context.Context, v domain.Viewer, all bool, p domain.Page) ([]domain.Layout, error)
	Get(ctx context.Context, id string) (domain.Layout, error)
	Create(ctx context.Context, l domain.Layout) (domain.Layout, error)
	Update(ctx context.Context, id string, fn func(*domain.Layout) error) (domain.Layout, error)
	Delete(ctx context.Context, id string) error
	// Preferences returns the preferences of v.Username, the zero value if
	// none are stored. A default layout that has been deleted, or is no
	// longer visible to v, reads as empty.
	Preferences(ctx context.Context, v domain.Viewer) (domain.Preferences, error)
	// SetPreferences stores the preferences of username. check is called
	// with the default layout, locked against deletion, unless it is empty;
	// a deleted or missing one fails with domain.ErrInvalidReference.
	SetPreferences(ctx context.Context, username string, p domain.Preferences, check func(domain.Layout) error) (domain.Preferences, error)
}

// ExportTemplateRepository persists the export templates.
type ExportTemplateRepository interface {
	EntityRepository[domain.ExportTemplate]
}

// ReportRepository persists the mission reports. Reports are never deleted.
type ReportRepository interface {
	// List returns the reports f selects, newest first, at most f.Limit.
	List(ctx context.Context, f domain.ReportFilter) ([]domain.Report, error)
	Get(ctx context.Context, id string) (domain.Report, error)
	// Create stores r, of the active mission r.MissionID made with the active
	// template r.TemplateID (else domain.ErrInvalidReference).
	Create(ctx context.Context, r domain.Report) (domain.Report, error)
	// Sign stores s as the signed report of the report with id, locked while
	// check runs on it. A report signed already fails with domain.ErrConflict.
	// s.UploadedAt is set by the repository.
	Sign(ctx context.Context, id string, s domain.ReportSigning, check func(domain.Report) error) (domain.Report, error)
	// Share replaces the users (users.id) and groups the report with id is
	// shared with.
	Share(ctx context.Context, id string, users, groups []string) (domain.Report, error)
}

// TemplateRenderer compiles and renders export template sources.
type TemplateRenderer interface {
	// Check returns an error describing where src fails to compile, nil if it
	// compiles.
	Check(src string) error
	// Render renders src with the variables of data.
	Render(src string, data map[string]any) (string, error)
}

// Attachment is a file a PDFConverter embeds in the PDF document it makes, as
// an attached file a PDF reader lists and saves.
type Attachment struct {
	// Name is the file name, unique among the attachments of a document.
	Name      string
	MediaType string
	// Open returns the content; the converter closes it.
	Open func(ctx context.Context) (io.ReadCloser, error)
}

// PDFConverter converts a self-contained HTML page to a PDF document.
type PDFConverter interface {
	// Convert returns the PDF document of html with attachments embedded.
	Convert(ctx context.Context, html string, attachments []Attachment) ([]byte, error)
}

// PDFForms adds the digital signature fields of reports to PDF documents and
// reads them back from the signed documents.
type PDFForms interface {
	// AddSignatureFields returns pdf with an empty signature field for each
	// of fields, in place of the first link annotation pointing at
	// domain.SignatureFieldURL of its name; the other links pointing there
	// are removed. A field without such a link fails.
	AddSignatureFields(pdf []byte, fields []domain.SignatureField) ([]byte, error)
	// SignatureFields returns the signature fields of the PDF document r by
	// name. A document that is not a PDF fails with an error wrapping
	// domain.ErrInvalid.
	SignatureFields(r io.ReadSeeker) (map[string]domain.SignatureFieldState, error)
}
