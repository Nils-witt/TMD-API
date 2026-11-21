package handler

import (
	"context"
	"io"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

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
	OpenEmail(ctx context.Context, id string) (domain.InboundEmail, io.ReadSeekCloser, error)
	OpenFile(ctx context.Context, id, fileID string) (domain.MessageFile, io.ReadSeekCloser, error)
	Receivers(ctx context.Context) ([]domain.MessageReceiverOption, error)
	UpdateTags(ctx context.Context, id string, tagIDs []string) (domain.Message, error)
}

// ImapAccountService manages the IMAP accounts.
type ImapAccountService interface {
	Create(ctx context.Context, a domain.ImapAccount) (domain.ImapAccount, error)
	Delete(ctx context.Context, id string) error
	Get(ctx context.Context, id string) (domain.ImapAccount, error)
	List(ctx context.Context) ([]domain.ImapAccount, error)
	SetPassword(ctx context.Context, id, password string) (domain.ImapAccount, error)
	Test(ctx context.Context, id string) (usecase.ImapTestResult, error)
	Update(ctx context.Context, id string, p usecase.ImapAccountPatch) (domain.ImapAccount, error)
}

// InboundEmailService reads the mail logs of the IMAP accounts.
type InboundEmailService interface {
	List(ctx context.Context, f domain.InboundEmailFilter) ([]domain.InboundEmail, string, error)
	OpenRaw(ctx context.Context, accountID, id string) (domain.InboundEmail, io.ReadSeekCloser, error)
	Retry(ctx context.Context, accountID, id string) (domain.InboundEmail, error)
}

// FunctionEmailAddressService manages the user functions' email addresses.
type FunctionEmailAddressService interface {
	Create(ctx context.Context, a domain.FunctionEmailAddress) (domain.FunctionEmailAddress, error)
	Delete(ctx context.Context, id string) error
	Functions(ctx context.Context) ([]domain.UserFunction, error)
	List(ctx context.Context) ([]domain.FunctionEmailAddress, error)
	Update(ctx context.Context, id string, p usecase.FunctionEmailAddressPatch) (domain.FunctionEmailAddress, error)
}

// MessageTagService manages the message tags.
type MessageTagService interface {
	Create(ctx context.Context, isAdmin bool, t domain.MessageTag) (domain.MessageTag, error)
	Delete(ctx context.Context, isAdmin bool, id string) error
	List(ctx context.Context, isAdmin, includeDeleted bool) ([]domain.MessageTag, error)
	Update(ctx context.Context, isAdmin bool, id string, p usecase.MessageTagPatch) (domain.MessageTag, error)
}

// MessageSettingsService manages the message settings.
type MessageSettingsService interface {
	Get(ctx context.Context) (domain.MessageSettings, error)
	Update(ctx context.Context, p usecase.MessageSettingsPatch) (domain.MessageSettings, error)
}

// ExportTemplateService manages the export templates.
type ExportTemplateService interface {
	Create(ctx context.Context, t domain.ExportTemplate) (domain.ExportTemplate, error)
	Delete(ctx context.Context, id string) error
	Get(ctx context.Context, id string) (domain.ExportTemplate, error)
	List(ctx context.Context, p domain.Page) ([]domain.ExportTemplate, string, error)
	Update(ctx context.Context, id string, p usecase.ExportTemplatePatch) (domain.ExportTemplate, error)
}

// GroupService lists groups and their members.
type GroupService interface {
	List(ctx context.Context, v usecase.GroupViewer) ([]domain.Group, error)
	Members(ctx context.Context, v usecase.GroupViewer, id string) (domain.Group, []domain.User, error)
}

// OverlayAccessService manages and answers who may see which overlay.
type OverlayAccessService interface {
	List(ctx context.Context) ([]domain.OverlayAccess, error)
	Grant(ctx context.Context, overlayID string, everyone bool, users, groups []string) (domain.OverlayAccess, error)
	Revoke(ctx context.Context, overlayID string) error
	Visible(ctx context.Context, c usecase.OverlayCaller, list []domain.Overlay) ([]domain.Overlay, error)
	Allowed(ctx context.Context, c usecase.OverlayCaller, overlayID string) (bool, error)
}

// IdentityService resolves the identity and permissions of a principal and
// manages its sessions.
type IdentityService interface {
	IsAdmin(p domain.Principal) bool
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
	Create(ctx context.Context, a usecase.LayoutActor, l domain.Layout) (domain.Layout, error)
	Delete(ctx context.Context, a usecase.LayoutActor, id string) error
	Get(ctx context.Context, a usecase.LayoutActor, id string) (domain.Layout, error)
	List(ctx context.Context, a usecase.LayoutActor, all bool, p domain.Page) ([]domain.Layout, string, error)
	Preferences(ctx context.Context, a usecase.LayoutActor) (domain.Preferences, error)
	SetDefaultLayout(ctx context.Context, a usecase.LayoutActor, id string) (domain.Preferences, error)
	Update(ctx context.Context, a usecase.LayoutActor, id string, p usecase.LayoutPatch) (domain.Layout, error)
}

// LogbookService manages log entries and files.
type LogbookService interface {
	CreateEntry(ctx context.Context, e domain.LogEntry, uploads []usecase.FileUpload) (domain.LogEntry, []domain.LogFile, error)
	GetEntry(ctx context.Context, id string) (domain.LogEntry, error)
	GetFile(ctx context.Context, id string) (domain.LogFile, error)
	ListEntries(ctx context.Context, f domain.LogFilter) ([]domain.LogEntry, string, error)
	ListFiles(ctx context.Context, f domain.LogFilter) ([]domain.LogFile, string, error)
	OpenFile(ctx context.Context, id string) (domain.LogFile, io.ReadSeekCloser, error)
	PinFile(ctx context.Context, id string, pinned bool) (domain.LogFile, error)
	RevokeEntry(ctx context.Context, id, reason string) (domain.LogEntry, error)
	RevokeFile(ctx context.Context, id, reason string) (domain.LogFile, error)
}

// MapSettingsService manages the map defaults.
type MapSettingsService interface {
	Get(ctx context.Context) (domain.MapSettings, error)
	Update(ctx context.Context, p usecase.MapSettingsPatch) (domain.MapSettings, error)
}

// MapStyleService manages the map styles.
type MapStyleService interface {
	Create(ctx context.Context, st domain.MapStyle) (domain.MapStyle, error)
	Delete(ctx context.Context, id string) error
	Get(ctx context.Context, id string) (domain.MapStyle, error)
	List(ctx context.Context, p domain.Page) ([]domain.MapStyle, string, error)
	Update(ctx context.Context, id string, p usecase.MapStylePatch) (domain.MapStyle, error)
}

// MissionExportService renders missions with export templates.
type MissionExportService interface {
	IntermediateReport(ctx context.Context, missionID, templateID string) (usecase.ExportPDF, error)
	Preview(ctx context.Context, missionID, src string, intermediate bool) (string, error)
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
	Create(ctx context.Context, c domain.MedicalCategory) (domain.MedicalCategory, error)
	Delete(ctx context.Context, id string) error
	Get(ctx context.Context, id string) (domain.MedicalCategory, error)
	List(ctx context.Context, p domain.Page) ([]domain.MedicalCategory, string, error)
	Update(ctx context.Context, id string, p usecase.MedicalCategoryPatch) (domain.MedicalCategory, error)
}

// MissionTypeService manages the mission types.
type MissionTypeService interface {
	Create(ctx context.Context, t domain.MissionType) (domain.MissionType, error)
	Delete(ctx context.Context, id string) error
	Get(ctx context.Context, id string) (domain.MissionType, error)
	List(ctx context.Context, p domain.Page) ([]domain.MissionType, string, error)
	Update(ctx context.Context, id string, p usecase.MissionTypePatch) (domain.MissionType, error)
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
	OpenPDF(ctx context.Context, id string, signed bool, v domain.ReportViewer) (domain.Report, io.ReadSeekCloser, error)
	Share(ctx context.Context, id string, sh usecase.ReportShares, v domain.ReportViewer) (domain.Report, error)
	Sign(ctx context.Context, id string, up usecase.SignedReport, v domain.ReportViewer) (domain.Report, error)
	Viewer(ctx context.Context, groups []string, isAdmin bool) (domain.ReportViewer, error)
}

// TaskService manages tasks.
type TaskService interface {
	Create(ctx context.Context, t domain.Task) (domain.Task, error)
	Get(ctx context.Context, id string) (domain.Task, error)
	List(ctx context.Context, f domain.TaskFilter) ([]domain.Task, string, error)
	SetArchived(ctx context.Context, id string, archived bool) (domain.Task, error)
	SetDone(ctx context.Context, id string, done bool) (domain.Task, error)
	Update(ctx context.Context, id string, p usecase.TaskPatch) (domain.Task, error)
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
	UpdateDestination(ctx context.Context, missionID string, p usecase.AddressPatch) (domain.TransportRequest, error)
}

// UHSService manages the UHS (Unfallhilfsstellen).
type UHSService interface {
	List(ctx context.Context, all, activeOnly bool) ([]domain.UHS, error)
	Get(ctx context.Context, id string) (domain.UHS, error)
	Create(ctx context.Context, u domain.UHS, scopeSet bool) (domain.UHS, error)
	Update(ctx context.Context, id string, p usecase.UHSPatch) (domain.UHS, error)
	Delete(ctx context.Context, id string) error
	Statistics(ctx context.Context, hours int) (domain.UHSStatisticsReport, error)
}

// UnitScopeService puts units into mission scopes.
type UnitScopeService interface {
	List(ctx context.Context, p domain.Page) ([]domain.UnitScope, string, error)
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

var (
	_ AuditService                = (*usecase.AuditService)(nil)
	_ BackupInstanceService       = (*usecase.BackupInstanceService)(nil)
	_ MCPTokenService             = (*usecase.MCPTokenService)(nil)
	_ CatalogService              = (*usecase.CatalogService)(nil)
	_ ExportTemplateService       = (*usecase.ExportTemplateService)(nil)
	_ GroupService                = (*usecase.GroupService)(nil)
	_ IdentityService             = (*usecase.IdentityService)(nil)
	_ LayoutService               = (*usecase.LayoutService)(nil)
	_ LogbookService              = (*usecase.LogbookService)(nil)
	_ MapSettingsService          = (*usecase.MapSettingsService)(nil)
	_ MessageService              = (*usecase.MessageService)(nil)
	_ ImapAccountService          = (*usecase.ImapAccountService)(nil)
	_ InboundEmailService         = (*usecase.InboundEmailService)(nil)
	_ FunctionEmailAddressService = (*usecase.FunctionEmailAddressService)(nil)
	_ MessageTagService           = (*usecase.MessageTagService)(nil)
	_ MessageSettingsService      = (*usecase.MessageSettingsService)(nil)
	_ MapStyleService             = (*usecase.MapStyleService)(nil)
	_ MissionExportService        = (*usecase.MissionExportService)(nil)
	_ MissionService              = (*usecase.MissionService)(nil)
	_ MissionTypeService          = (*usecase.MissionTypeService)(nil)
	_ MissionUnitService          = (*usecase.MissionUnitService)(nil)
	_ OverlayAccessService        = (*usecase.OverlayAccessService)(nil)
	_ PermissionService           = (*usecase.PermissionService)(nil)
	_ ReportService               = (*usecase.ReportService)(nil)
	_ TaskService                 = (*usecase.TaskService)(nil)
	_ UnitScopeService            = (*usecase.UnitScopeService)(nil)
	_ UserService                 = (*usecase.UserService)(nil)
	_ WorkflowService             = (*usecase.WorkflowService)(nil)
)
