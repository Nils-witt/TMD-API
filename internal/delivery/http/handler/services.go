package handler

import (
	"context"
	"io"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// EntityService is the shape of a service managing one kind of entity: T is
// the entity, P the patch Update applies to it. List returns a page and the
// cursor of the next one.
type EntityService[T, P any] interface {
	Create(ctx context.Context, e T) (T, error)
	Delete(ctx context.Context, id string) error
	Get(ctx context.Context, id string) (T, error)
	List(ctx context.Context, p domain.Page) ([]T, string, error)
	Update(ctx context.Context, id string, p P) (T, error)
}

// The use cases the handlers depend on, as consumer-side interfaces holding
// only the methods the handlers call, so handlers can be tested with fakes.
// The usecase services implement them (checked below).

// AuditService reads the audit log.
type AuditService interface {
	List(ctx context.Context, f domain.AuditFilter) (entries []domain.AuditEntry, next string, err error)
}

// BackupInstanceService manages the go-backup-tool instances.
type BackupInstanceService interface {
	Create(ctx context.Context, b domain.BackupInstance, token string) (domain.BackupInstance, error)
	Delete(ctx context.Context, id string) error
	Get(ctx context.Context, id string) (domain.BackupInstance, error)
	List(ctx context.Context) ([]domain.BackupInstance, error)
	Update(ctx context.Context, id string, p usecase.BackupInstancePatch) (domain.BackupInstance, error)
}

// InstanceService manages the instances of the stack.
type InstanceService interface {
	Create(ctx context.Context, in domain.Instance) (domain.Instance, error)
	Delete(ctx context.Context, id string) error
	Get(ctx context.Context, id string) (domain.Instance, error)
	List(ctx context.Context) ([]domain.Instance, error)
	Update(ctx context.Context, id string, p usecase.InstancePatch) (domain.Instance, error)
}

// CatalogService manages one catalog.
type CatalogService interface {
	CreateEntry(ctx context.Context, e domain.CatalogEntry) (domain.CatalogEntry, error)
	Delete(ctx context.Context, id string) error
	Get(ctx context.Context, id string) (domain.CatalogEntry, error)
	Kind() domain.CatalogKind
	List(ctx context.Context, p domain.Page) ([]domain.CatalogEntry, string, error)
	UpdateEntry(ctx context.Context, id string, p usecase.CatalogPatch) (domain.CatalogEntry, error)
}

// MessageService manages the messages of the session's scope.
type MessageService interface {
	Acknowledge(ctx context.Context, id string) (domain.Message, error)
	Create(ctx context.Context, d usecase.MessageDraft) (domain.Message, error)
	Get(ctx context.Context, id string) (domain.Message, error)
	List(ctx context.Context, q usecase.MessageQuery) ([]domain.Message, string, error)
	OpenFile(ctx context.Context, id, fileID string) (domain.MessageFile, io.ReadSeekCloser, error)
	Receivers(ctx context.Context) ([]domain.MessageReceiverOption, error)
	UpdateTags(ctx context.Context, id string, tagIDs []string) (domain.Message, error)
}

// MessageTagService manages the message tags.
type MessageTagService interface {
	Create(ctx context.Context, t domain.MessageTag) (domain.MessageTag, error)
	Delete(ctx context.Context, id string) error
	List(ctx context.Context) ([]domain.MessageTag, error)
	ListIncludingDeleted(ctx context.Context) ([]domain.MessageTag, error)
	Update(ctx context.Context, id string, p usecase.MessageTagPatch) (domain.MessageTag, error)
}

// MessageSettingsService manages the message settings.
type MessageSettingsService interface {
	Get(ctx context.Context) (domain.MessageSettings, error)
	Update(ctx context.Context, p usecase.MessageSettingsPatch) (domain.MessageSettings, error)
}

// MissionSettingsService manages the mission settings.
type MissionSettingsService interface {
	Get(ctx context.Context) (domain.MissionSettings, error)
	Update(ctx context.Context, p usecase.MissionSettingsPatch) (domain.MissionSettings, error)
}

// ExportTemplateService manages the export templates.
type ExportTemplateService interface {
	EntityService[domain.ExportTemplate, usecase.ExportTemplatePatch]
}

// GroupService lists groups and their members.
type GroupService interface {
	List(ctx context.Context) ([]domain.Group, error)
	Members(ctx context.Context, id string) (domain.Group, []domain.User, error)
}

// IdentityService resolves the identity and permissions of a principal and
// manages its sessions.
type IdentityService interface {
	WhoAmI(p domain.Principal, a usecase.Access) usecase.Identity
	Functions(ctx context.Context, p domain.Principal) ([]domain.UserFunction, error)
	StartSession(ctx context.Context, p domain.Principal, c usecase.SessionChoice, userAgent string) (domain.Session, usecase.Access, error)
	SwitchSession(ctx context.Context, p domain.Principal, currentID string, c usecase.SessionChoice, userAgent string) (domain.Session, usecase.Access, error)
	EndOwnSession(ctx context.Context, p domain.Principal, id string) error
	OwnSessions(ctx context.Context, p domain.Principal) ([]domain.Session, error)
	Sessions(ctx context.Context) ([]domain.Session, error)
	ScopeSessions(ctx context.Context) ([]domain.Session, error)
	EndSession(ctx context.Context, id string) error
	KeepAlive(ctx context.Context, p domain.Principal, id string) error
}

// UserFunctionService manages the user functions.
type UserFunctionService interface {
	List(ctx context.Context) ([]domain.UserFunction, error)
	Get(ctx context.Context, id string) (domain.UserFunction, error)
	Create(ctx context.Context, f domain.UserFunction) (domain.UserFunction, error)
	Update(ctx context.Context, id string, p usecase.UserFunctionPatch) (domain.UserFunction, error)
	Delete(ctx context.Context, id string) error
	SetPermissions(ctx context.Context, id string, perms []string) (domain.UserFunction, error)
	SetGroups(ctx context.Context, id string, groupIDs []string) (domain.UserFunction, error)
	SetViews(ctx context.Context, id string, views, pages []string) (domain.UserFunction, error)
}

// LayoutService manages dashboard layouts and user preferences.
type LayoutService interface {
	Create(ctx context.Context, l domain.Layout) (domain.Layout, error)
	Delete(ctx context.Context, id string) error
	Get(ctx context.Context, id string) (domain.Layout, error)
	List(ctx context.Context, p domain.Page) ([]domain.Layout, string, error)
	ListAll(ctx context.Context, p domain.Page) ([]domain.Layout, string, error)
	Preferences(ctx context.Context) (domain.Preferences, error)
	SetDefaultLayout(ctx context.Context, id string) (domain.Preferences, error)
	Update(ctx context.Context, id string, p usecase.LayoutPatch) (domain.Layout, error)
}

// LogbookService manages log entries and files.
type LogbookService interface {
	CreateEntry(ctx context.Context, e domain.LogEntry, uploads []usecase.FileUpload) (domain.LogEntry, []domain.LogFile, error)
	GetEntry(ctx context.Context, id string) (domain.LogEntry, error)
	GetFile(ctx context.Context, id string) (domain.LogFile, error)
	ListEntries(ctx context.Context, f domain.LogFilter) ([]domain.LogEntry, string, error)
	ListFiles(ctx context.Context, f domain.LogFilter) ([]domain.LogFile, string, error)
	OpenFile(ctx context.Context, id string) (domain.LogFile, io.ReadSeekCloser, error)
	PinFile(ctx context.Context, id string) (domain.LogFile, error)
	UnpinFile(ctx context.Context, id string) (domain.LogFile, error)
	RevokeEntry(ctx context.Context, id, reason string) (domain.LogEntry, error)
	RevokeFile(ctx context.Context, id, reason string) (domain.LogFile, error)
}

// ServiceURLsService manages the URLs of the services the SPA calls itself.
type ServiceURLsService interface {
	Get(ctx context.Context) (domain.ServiceURLs, error)
	Update(ctx context.Context, p usecase.ServiceURLsPatch) (domain.ServiceURLs, error)
}

// MapSettingsService manages the map defaults.
type MapSettingsService interface {
	Get(ctx context.Context) (domain.MapSettings, error)
	Update(ctx context.Context, p usecase.MapSettingsPatch) (domain.MapSettings, error)
}

// ScopeMapSettingsService manages the map defaults of the session's scope.
type ScopeMapSettingsService interface {
	Get(ctx context.Context) (domain.ScopeMapSettings, error)
	Update(ctx context.Context, p usecase.ScopeMapSettingsPatch) (domain.ScopeMapSettings, error)
	Clear(ctx context.Context) (domain.ScopeMapSettings, error)
}

// UnitTypeService manages the unit types of the AAO.
type UnitTypeService interface {
	EntityService[domain.UnitType, usecase.UnitTypePatch]
	Units(ctx context.Context, id string) ([]domain.Unit, error)
}

// AaoRuleService manages the AAO rules.
type AaoRuleService interface {
	EntityService[domain.AaoRule, usecase.AaoRulePatch]
}

// AaoSubstitutionService manages the AAO substitutions, which are few and
// not paged.
type AaoSubstitutionService interface {
	List(ctx context.Context, f domain.AaoSubstitutionFilter) ([]domain.AaoSubstitution, error)
	Get(ctx context.Context, id string) (domain.AaoSubstitution, error)
	Create(ctx context.Context, s domain.AaoSubstitution) (domain.AaoSubstitution, error)
	Update(ctx context.Context, id string, p usecase.AaoSubstitutionPatch) (domain.AaoSubstitution, error)
	Delete(ctx context.Context, id string) error
}

// AaoSettingsService manages the AAO settings.
type AaoSettingsService interface {
	Get(ctx context.Context) (domain.AaoSettings, error)
	Update(ctx context.Context, p usecase.AaoSettingsPatch) (domain.AaoSettings, error)
}

// AaoService proposes units for missions and assigns them.
type AaoService interface {
	Proposal(ctx context.Context, missionID string) (domain.Proposal, error)
	Candidates(ctx context.Context, missionID, itemID string, offset, limit int) (domain.ProposalCandidates, error)
	Assign(ctx context.Context, missionID string, units []domain.AaoAssignment, alarm bool) ([]domain.AaoAssignResult, error)
	Alarm(ctx context.Context, missionUnitID string) error
	Notify(ctx context.Context, missionUnitID string, notice domain.MissionNotice) error
}

// MapStyleService manages the map styles.
type MapStyleService interface {
	EntityService[domain.MapStyle, usecase.MapStylePatch]
}

// WMTSLayerService manages the WMTS layers. Its Create takes the fields of the
// new layer as a patch of an empty one.
type WMTSLayerService interface {
	List(ctx context.Context, p domain.Page) ([]domain.WMTSLayer, string, error)
	Get(ctx context.Context, id string) (domain.WMTSLayer, error)
	Create(ctx context.Context, p usecase.WMTSLayerPatch) (domain.WMTSLayer, error)
	Update(ctx context.Context, id string, p usecase.WMTSLayerPatch) (domain.WMTSLayer, error)
	Delete(ctx context.Context, id string) error
}

// MissionExportService renders missions with export templates.
type MissionExportService interface {
	IntermediateReport(ctx context.Context, missionID, templateID string) (usecase.ExportPDF, error)
	Preview(ctx context.Context, p usecase.TemplatePreview) (string, error)
}

// MissionService manages missions.
type MissionService interface {
	Create(ctx context.Context, m domain.Mission) (domain.Mission, error)
	Delete(ctx context.Context, id string) error
	Get(ctx context.Context, id string) (domain.Mission, error)
	List(ctx context.Context, f domain.MissionFilter) ([]domain.Mission, string, error)
	Search(ctx context.Context, q domain.MissionSearch) (domain.MissionSearchPage, error)
	Update(ctx context.Context, id string, p usecase.MissionPatch) (domain.Mission, error)
}

// MedicalCategoryService manages the medical categories.
type MedicalCategoryService interface {
	EntityService[domain.MedicalCategory, usecase.MedicalCategoryPatch]
}

// SketchService manages the tactical sketch of the caller's session scope.
type SketchService interface {
	ListShapes(ctx context.Context, p domain.Page) ([]domain.SketchShape, string, error)
	PutShape(ctx context.Context, s domain.SketchShape) (domain.SketchShape, bool, error)
	DeleteShape(ctx context.Context, id string) error
	ListGroups(ctx context.Context, p domain.Page) ([]domain.SketchGroup, string, error)
	ListSubScopeShapes(ctx context.Context, p domain.Page) ([]domain.SketchShape, string, error)
	ListSubScopeGroups(ctx context.Context, p domain.Page) ([]domain.SketchGroup, string, error)
	PutGroup(ctx context.Context, g domain.SketchGroup) (domain.SketchGroup, bool, error)
	DeleteGroup(ctx context.Context, id string) error
	Clear(ctx context.Context) error
	Commit(ctx context.Context, description string, ops []domain.SketchOp) (domain.Sketch, error)
	History(ctx context.Context, p domain.Page) ([]domain.SketchHistoryEntry, string, error)
	ClearHistory(ctx context.Context) error
	Timeline(ctx context.Context, p domain.Page) ([]domain.SketchTimelinePoint, string, error)
	TimelinePoint(ctx context.Context, id string) (domain.SketchTimelinePoint, error)
}

// TextBlockService manages the text blocks of the logbook.
type TextBlockService interface {
	EntityService[domain.TextBlock, usecase.TextBlockPatch]
}

// MissionTypeService manages the mission types.
type MissionTypeService interface {
	EntityService[domain.MissionType, usecase.MissionTypePatch]
}

// MissionUnitService assigns units to missions.
type MissionUnitService interface {
	Assign(ctx context.Context, missionID, unitID string) (domain.MissionUnit, error)
	Get(ctx context.Context, id string) (domain.MissionUnit, error)
	List(ctx context.Context, f domain.MissionUnitFilter) ([]domain.MissionUnit, string, error)
	Release(ctx context.Context, id string) (domain.MissionUnit, error)
}

// PermissionService manages the permissions granted to groups.
type PermissionService interface {
	Catalog() []domain.PermissionInfo
	GroupPermissions(ctx context.Context, id string) ([]string, error)
	SetGroupPermissions(ctx context.Context, id string, perms []string) ([]string, error)
	UserPermissions(ctx context.Context, id string) ([]string, error)
	SetUserPermissions(ctx context.Context, id string, perms []string) ([]string, error)
}

// ReportService manages mission reports.
type ReportService interface {
	Create(ctx context.Context, missionID, templateID string) (domain.Report, error)
	Get(ctx context.Context, id string, v domain.ReportViewer) (domain.Report, error)
	List(ctx context.Context, f domain.ReportFilter) ([]domain.Report, string, error)
	OpenPDF(ctx context.Context, id string, v domain.ReportViewer) (domain.Report, io.ReadSeekCloser, error)
	OpenSignedPDF(ctx context.Context, id string, v domain.ReportViewer) (domain.Report, io.ReadSeekCloser, error)
	Share(ctx context.Context, id string, sh usecase.ReportShares, v domain.ReportViewer) (domain.Report, error)
	Sign(ctx context.Context, id string, up usecase.SignedReport, v domain.ReportViewer) (domain.Report, error)
	Viewer(ctx context.Context) (domain.ReportViewer, error)
}

// TaskService manages tasks.
type TaskService interface {
	Create(ctx context.Context, t domain.Task) (domain.Task, error)
	Get(ctx context.Context, id string) (domain.Task, error)
	List(ctx context.Context, f domain.TaskFilter) ([]domain.Task, string, error)
	Archive(ctx context.Context, id string) (domain.Task, error)
	Unarchive(ctx context.Context, id string) (domain.Task, error)
	MarkDone(ctx context.Context, id string) (domain.Task, error)
	MarkUndone(ctx context.Context, id string) (domain.Task, error)
	Update(ctx context.Context, id string, p usecase.TaskPatch) (domain.Task, error)
	Execute(ctx context.Context, id string) (domain.Task, error)
}

// PatientService manages patients and their links to missions.
type PatientService interface {
	List(ctx context.Context, f domain.PatientFilter) ([]domain.Patient, string, error)
	Get(ctx context.Context, id string) (domain.Patient, error)
	Create(ctx context.Context, p domain.Patient, missionIDs []string, uhsID string) (domain.Patient, error)
	Update(ctx context.Context, id string, p usecase.PatientPatch) (domain.Patient, error)
	Delete(ctx context.Context, id, reason string) error
	Link(ctx context.Context, id, missionID string) (domain.Patient, error)
	Unlink(ctx context.Context, id, missionID, reason string) (domain.Patient, error)
	AssignUHS(ctx context.Context, id, uhsID string) (domain.Patient, error)
	ArriveUHS(ctx context.Context, id string) (domain.Patient, error)
	ReleaseUHS(ctx context.Context, id, reason string) (domain.Patient, error)
	CheckoutUHS(ctx context.Context, id string) (domain.Patient, error)
	Stays(ctx context.Context, id string) ([]domain.PatientStay, error)
}

// TransportService handles the transport requests of UHS functions.
type TransportService interface {
	Request(ctx context.Context, patientID, typeID string) (domain.TransportRequest, error)
	Latest(ctx context.Context, patientID string) (domain.TransportRequest, error)
	List(ctx context.Context, patientID string) ([]domain.TransportRequest, error)
	UpdateDestination(ctx context.Context, missionID string, p usecase.AddressPatch) (domain.TransportRequest, error)
}

// UHSService manages the UHS (Unfallhilfsstellen).
type UHSService interface {
	ListInScope(ctx context.Context, q usecase.UHSQuery) ([]domain.UHS, error)
	ListAll(ctx context.Context, q usecase.UHSQuery) ([]domain.UHS, error)
	Get(ctx context.Context, id string) (domain.UHS, error)
	Create(ctx context.Context, u domain.UHS, scopeSet bool) (domain.UHS, error)
	Update(ctx context.Context, id string, p usecase.UHSPatch) (domain.UHS, error)
	Delete(ctx context.Context, id string) error
	Statistics(ctx context.Context, hours int) (domain.UHSStatisticsReport, error)
}

// UnitScopeService puts units into mission scopes.
type UnitScopeService interface {
	List(ctx context.Context, p domain.Page, all bool) ([]domain.UnitScope, string, error)
	Set(ctx context.Context, unitID, scopeID string) (domain.UnitScope, error)
	UnitAccess
}

// UserService reads the known users.
type UserService interface {
	Get(ctx context.Context, id string) (domain.User, error)
	List(ctx context.Context) ([]domain.User, error)
}

// WorkflowService manages the workflows.
type WorkflowService interface {
	Catalog() ([]domain.WorkflowNodeType, []domain.WorkflowCompareOp)
	Create(ctx context.Context, w domain.Workflow) (domain.Workflow, error)
	Delete(ctx context.Context, id string) error
	Get(ctx context.Context, id string) (domain.Workflow, error)
	List(ctx context.Context, p domain.Page) ([]domain.Workflow, string, error)
	Update(ctx context.Context, id string, p usecase.WorkflowPatch) (domain.Workflow, error)
}

// WorkerInboxService shows the worker inbox and dismisses or retries its
// failed rows.
type WorkerInboxService interface {
	List(ctx context.Context, f domain.InboxFilter) ([]domain.InboxRow, string, error)
	Get(ctx context.Context, id string) (domain.InboxRow, error)
	Dismiss(ctx context.Context, id string) error
	Retry(ctx context.Context, id string) (domain.InboxRow, error)
}

var (
	_ WorkerInboxService      = (*usecase.WorkerInboxService)(nil)
	_ AuditService            = (*usecase.AuditService)(nil)
	_ BackupInstanceService   = (*usecase.BackupInstanceService)(nil)
	_ CatalogService          = (*usecase.CatalogService)(nil)
	_ ExportTemplateService   = (*usecase.ExportTemplateService)(nil)
	_ GroupService            = (*usecase.GroupService)(nil)
	_ IdentityService         = (*usecase.IdentityService)(nil)
	_ LayoutService           = (*usecase.LayoutService)(nil)
	_ LogbookService          = (*usecase.LogbookService)(nil)
	_ MapSettingsService      = (*usecase.MapSettingsService)(nil)
	_ UnitTypeService         = (*usecase.UnitTypeService)(nil)
	_ AaoRuleService          = (*usecase.AaoRuleService)(nil)
	_ AaoSubstitutionService  = (*usecase.AaoSubstitutionService)(nil)
	_ AaoSettingsService      = (*usecase.AaoSettingsService)(nil)
	_ AaoService              = (*usecase.AaoService)(nil)
	_ ServiceURLsService      = (*usecase.ServiceURLsService)(nil)
	_ MessageService          = (*usecase.MessageService)(nil)
	_ MessageTagService       = (*usecase.MessageTagService)(nil)
	_ MessageSettingsService  = (*usecase.MessageSettingsService)(nil)
	_ MissionSettingsService  = (*usecase.MissionSettingsService)(nil)
	_ MapStyleService         = (*usecase.MapStyleService)(nil)
	_ WMTSLayerService        = (*usecase.WMTSLayerService)(nil)
	_ MissionExportService    = (*usecase.MissionExportService)(nil)
	_ MissionService          = (*usecase.MissionService)(nil)
	_ MissionTypeService      = (*usecase.MissionTypeService)(nil)
	_ MissionUnitService      = (*usecase.MissionUnitService)(nil)
	_ PermissionService       = (*usecase.PermissionService)(nil)
	_ ReportService           = (*usecase.ReportService)(nil)
	_ TaskService             = (*usecase.TaskService)(nil)
	_ SketchService           = (*usecase.SketchService)(nil)
	_ ScopeMapSettingsService = (*usecase.ScopeMapSettingsService)(nil)
	_ TextBlockService        = (*usecase.TextBlockService)(nil)
	_ UnitScopeService        = (*usecase.UnitScopeService)(nil)
	_ UserService             = (*usecase.UserService)(nil)
	_ WorkflowService         = (*usecase.WorkflowService)(nil)
)
