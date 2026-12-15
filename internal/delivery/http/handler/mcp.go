package handler

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"nilswitt.dev/tmd-kit/buildinfo"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// MCPDeps are the read-only services the MCP tools query. Units may be nil;
// list_units is then not offered.
type MCPDeps struct {
	Missions     MissionService
	Logbook      LogbookService
	Tasks        TaskService
	MissionUnits MissionUnitService
	Units        Units
	Patients     PatientService
	// Aao may be nil; aao_proposal is then not offered.
	Aao   AaoService
	Build buildinfo.Info
}

// NewMCPHandler serves the Model Context Protocol (Streamable HTTP, stateless,
// JSON responses) with read-only tools over the use cases. It must run behind
// the authentication and permission middleware: the tools act as the caller,
// whose actor and permissions the request context carries.
func NewMCPHandler(d MCPDeps) http.Handler {
	version := d.Build.Version
	if version == "" {
		version = "dev"
	}

	s := mcp.NewServer(&mcp.Implementation{Name: "tmd-api", Version: version}, &mcp.ServerOptions{
		Instructions: "Read-only access to missions, their logbook, tasks, assigned units, patients and AAO proposals. " +
			"Timestamps are RFC 3339 in UTC. Lists are paged: pass next_before as before to get the next page.",
	})
	t := mcpToolSet{d: d}
	addReadTool(s, "search_missions", "Search missions of any status and age. Every filter matches case-insensitively as a substring; results are paged by page and page_size.", t.searchMissions)
	addReadTool(s, "get_mission", "Get one mission by its ID.", t.getMission)
	addReadTool(s, "list_log_entries", "List the logbook entries of a mission, newest first.", t.listLogEntries)
	addReadTool(s, "list_tasks", "List the tasks of a mission.", t.listTasks)
	addReadTool(s, "list_mission_units", "List unit assignments, either of one mission or every active one.", t.listMissionUnits)

	if d.Patients != nil {
		addReadTool(s, "list_patients", "List patients, newest first. Needs the permission patients.view; "+
			"patients whose missions all closed more than 24 hours ago also need patients.archive.view.", t.listPatients)
		addReadTool(s, "get_patient", "Get one patient by its ID.", t.getPatient)
	}

	if d.Aao != nil {
		addReadTool(s, "aao_proposal", "Propose units for a mission by its AAO rule (Alarm- und Ausrückeordnung): "+
			"per required unit type, the nearest free units and substitutes, and what is still missing. "+
			"status says why there is no proposal: not_dispatchable, no_rule, no_location or units_unavailable.", t.aaoProposal)
	}

	if d.Units != nil {
		addReadTool(s, "list_units", "List every unit with its FMS status, pending status requests and position.", t.listUnits)
	}

	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s },
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
}

// addReadTool registers a read-only tool whose errors are mapped to safe
// messages. Its input schema is inferred from In. It declares no output
// schema: results are the REST response shapes (see the OpenAPI spec), whose
// nullable fields an inferred schema would reject.
func addReadTool[In, Out any](s *mcp.Server, name, desc string, h func(context.Context, In) (Out, error)) {
	tool := &mcp.Tool{Name: name, Description: desc, Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true}}
	mcp.AddTool(s, tool, func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
		out, err := h(ctx, in)
		if err != nil {
			return nil, nil, mcpError(ctx, name, err)
		}

		return nil, out, nil
	})
}

// mcpError turns a use case error into the message of a tool error, keeping
// internal details in the log.
func mcpError(ctx context.Context, tool string, err error) error {
	if _, detail, ok := classifyError(err); ok {
		return errors.New(detail)
	}

	if inv, ok := errors.AsType[invalidInputError](err); ok {
		return inv
	}

	slog.ErrorContext(ctx, "MCP tool failed", "tool", tool, "error", err)

	return errors.New("internal error")
}

// invalidInputError is a tool input the tool itself rejects.
type invalidInputError string

func (e invalidInputError) Error() string { return string(e) }

type mcpToolSet struct{ d MCPDeps }

// MCPMissionSearchInput are the search_missions arguments.
type MCPMissionSearchInput struct {
	Query       string `json:"query,omitempty" jsonschema:"matches the ID, event, mission type, any address part, callee, callee phone or any tag"`
	Event       string `json:"event,omitempty" jsonschema:"matches the occurred event"`
	Status      string `json:"status,omitempty" jsonschema:"exact mission status"`
	Street      string `json:"street,omitempty"`
	City        string `json:"city,omitempty"`
	District    string `json:"district,omitempty"`
	Object      string `json:"object,omitempty" jsonschema:"matches the address object name"`
	Callee      string `json:"callee,omitempty" jsonschema:"matches the callee or the callee phone"`
	Tag         string `json:"tag,omitempty"`
	Unit        string `json:"unit,omitempty" jsonschema:"matches the name, call sign or ID of a unit ever assigned"`
	CreatedFrom string `json:"created_from,omitempty" jsonschema:"RFC 3339 time, inclusive lower bound of created_at"`
	CreatedTo   string `json:"created_to,omitempty" jsonschema:"RFC 3339 time, exclusive upper bound of created_at"`
	Sort        string `json:"sort,omitempty"`
	Order       string `json:"order,omitempty" jsonschema:"asc or desc"`
	Page        int    `json:"page,omitempty" jsonschema:"1-based page number"`
	PageSize    int    `json:"page_size,omitempty"`
}

func (t mcpToolSet) searchMissions(ctx context.Context, in MCPMissionSearchInput) (MissionSearchResponse, error) {
	from, err := parseMCPTime("created_from", in.CreatedFrom)
	if err != nil {
		return MissionSearchResponse{}, err
	}

	to, err := parseMCPTime("created_to", in.CreatedTo)
	if err != nil {
		return MissionSearchResponse{}, err
	}

	if in.Page < 0 || in.PageSize < 0 {
		return MissionSearchResponse{}, invalidInputError("page and page_size must be positive")
	}

	q := strings.TrimSpace

	res, err := t.d.Missions.Search(ctx, domain.MissionSearch{
		Text: q(in.Query), OccurredEvent: q(in.Event), Status: domain.MissionStatus(q(in.Status)),
		Street: q(in.Street), City: q(in.City), District: q(in.District), ObjectName: q(in.Object),
		Callee: q(in.Callee), Tag: q(in.Tag), Unit: q(in.Unit), CreatedFrom: from, CreatedTo: to,
		Sort: domain.MissionSort(q(in.Sort)), Order: domain.SortOrder(q(in.Order)), Page: in.Page, PageSize: in.PageSize,
	})
	if err != nil {
		return MissionSearchResponse{}, err
	}

	resp := MissionSearchResponse{
		Missions: make([]MissionResponse, 0, len(res.Missions)),
		Total:    res.Total, Page: res.Page, PageSize: res.PageSize,
	}
	for _, m := range res.Missions {
		resp.Missions = append(resp.Missions, toMissionResponse(m))
	}

	return resp, nil
}

// MCPIDInput is the argument of the tools getting one entity.
type MCPIDInput struct {
	ID string `json:"id" jsonschema:"the entity ID"`
}

func (t mcpToolSet) getMission(ctx context.Context, in MCPIDInput) (MissionResponse, error) {
	m, err := t.d.Missions.Get(ctx, in.ID)
	if err != nil {
		return MissionResponse{}, err
	}

	return toMissionResponse(m), nil
}

// MCPMissionPageInput are the arguments of the per-mission list tools.
type MCPMissionPageInput struct {
	Mission string `json:"mission" jsonschema:"the mission ID"`
	Before  string `json:"before,omitempty" jsonschema:"next_before of the previous page"`
	Limit   int    `json:"limit,omitempty" jsonschema:"page size"`
}

func (in MCPMissionPageInput) page() domain.Page {
	return domain.Page{Before: in.Before, Limit: in.Limit}
}

// MCPLogEntriesOutput is a page of log entries.
type MCPLogEntriesOutput struct {
	LogEntries []LogEntryResponse `json:"log_entries"`
	NextBefore string             `json:"next_before,omitempty"`
}

func (t mcpToolSet) listLogEntries(ctx context.Context, in MCPMissionPageInput) (MCPLogEntriesOutput, error) {
	entries, next, err := t.d.Logbook.ListEntries(ctx, domain.LogFilter{MissionID: in.Mission, Page: in.page()})
	if err != nil {
		return MCPLogEntriesOutput{}, err
	}

	out := MCPLogEntriesOutput{LogEntries: make([]LogEntryResponse, 0, len(entries)), NextBefore: next}
	for _, e := range entries {
		out.LogEntries = append(out.LogEntries, toLogEntryResponse(e))
	}

	return out, nil
}

// MCPTasksOutput is a page of tasks.
type MCPTasksOutput struct {
	Tasks      []TaskResponse `json:"tasks"`
	NextBefore string         `json:"next_before,omitempty"`
}

func (t mcpToolSet) listTasks(ctx context.Context, in MCPMissionPageInput) (MCPTasksOutput, error) {
	tasks, next, err := t.d.Tasks.List(ctx, domain.TaskFilter{MissionID: in.Mission, Page: in.page()})
	if err != nil {
		return MCPTasksOutput{}, err
	}

	out := MCPTasksOutput{Tasks: make([]TaskResponse, 0, len(tasks)), NextBefore: next}
	for _, task := range tasks {
		r := toTaskResponse(task)
		if r.Action != nil {
			// Only the kind: where a webhook goes is not for AI clients.
			r.Action = &TaskActionResponse{Kind: r.Action.Kind}
		}

		out.Tasks = append(out.Tasks, r)
	}

	return out, nil
}

// MCPMissionUnitsInput are the list_mission_units arguments.
type MCPMissionUnitsInput struct {
	Mission string `json:"mission,omitempty" jsonschema:"the mission ID; omit with active to list every current assignment"`
	Active  bool   `json:"active,omitempty" jsonschema:"only assignments not released yet"`
	Before  string `json:"before,omitempty" jsonschema:"next_before of the previous page"`
	Limit   int    `json:"limit,omitempty" jsonschema:"page size"`
}

// MCPMissionUnitsOutput is a page of unit assignments.
type MCPMissionUnitsOutput struct {
	MissionUnits []MissionUnitResponse `json:"mission_units"`
	NextBefore   string                `json:"next_before,omitempty"`
}

func (t mcpToolSet) listMissionUnits(ctx context.Context, in MCPMissionUnitsInput) (MCPMissionUnitsOutput, error) {
	list, next, err := t.d.MissionUnits.List(ctx, domain.MissionUnitFilter{
		MissionID: in.Mission, Active: in.Active, Before: in.Before, Limit: in.Limit,
	})
	if err != nil {
		return MCPMissionUnitsOutput{}, err
	}

	out := MCPMissionUnitsOutput{MissionUnits: make([]MissionUnitResponse, 0, len(list)), NextBefore: next}
	for _, u := range list {
		out.MissionUnits = append(out.MissionUnits, toMissionUnitResponse(u))
	}

	return out, nil
}

// MCPAaoProposalInput are the aao_proposal arguments.
type MCPAaoProposalInput struct {
	MissionID string `json:"mission_id" jsonschema:"the mission ID"`
}

// aaoProposal answers what GET /api/v1/missions/{id}/aao-proposal does, with
// the same permission and scope checks (in the use case).
func (t mcpToolSet) aaoProposal(ctx context.Context, in MCPAaoProposalInput) (ProposalResponse, error) {
	p, err := t.d.Aao.Proposal(ctx, in.MissionID)
	if err != nil {
		return ProposalResponse{}, err
	}

	return toProposalResponse(p), nil
}

// MCPPatientsInput are the list_patients arguments.
type MCPPatientsInput struct {
	Mission string `json:"mission,omitempty" jsonschema:"only patients linked to this mission ID"`
	Scope   string `json:"scope,omitempty" jsonschema:"only patients linked to a mission in this mission scope ID, or global for the missions without one"`
	Query   string `json:"query,omitempty" jsonschema:"every word must match the first or last name"`
	Event   string `json:"event,omitempty" jsonschema:"matches the event"`
	Closed  bool   `json:"closed,omitempty" jsonschema:"also list patients whose missions are all closed"`
	Before  string `json:"before,omitempty" jsonschema:"next_before of the previous page"`
	Limit   int    `json:"limit,omitempty" jsonschema:"page size"`
}

// MCPPatientsOutput is a page of patients.
type MCPPatientsOutput struct {
	Patients   []PatientResponse `json:"patients"`
	NextBefore string            `json:"next_before,omitempty"`
}

func (t mcpToolSet) listPatients(ctx context.Context, in MCPPatientsInput) (MCPPatientsOutput, error) {
	list, next, err := t.d.Patients.List(ctx, domain.PatientFilter{
		MissionID: strings.TrimSpace(in.Mission), Scope: in.Scope, Words: usecase.SearchWords(in.Query),
		Event: in.Event, IncludeClosed: in.Closed, Before: in.Before, Limit: in.Limit,
	})
	if err != nil {
		return MCPPatientsOutput{}, err
	}

	out := MCPPatientsOutput{Patients: make([]PatientResponse, 0, len(list)), NextBefore: next}
	for _, p := range list {
		out.Patients = append(out.Patients, toPatientResponse(p))
	}

	return out, nil
}

func (t mcpToolSet) getPatient(ctx context.Context, in MCPIDInput) (PatientResponse, error) {
	p, err := t.d.Patients.Get(ctx, in.ID)
	if err != nil {
		return PatientResponse{}, err
	}

	return toPatientResponse(p), nil
}

// MCPNoInput is the argument of the tools without parameters.
type MCPNoInput struct{}

func (t mcpToolSet) listUnits(_ context.Context, _ MCPNoInput) (UnitsResponse, error) {
	units := t.d.Units.Units()

	out := UnitsResponse{Enabled: true, Connected: t.d.Units.Connected(), Units: make([]UnitResponse, len(units))}
	for i, u := range units {
		out.Units[i] = toUnitResponse(u)
	}

	return out, nil
}

func parseMCPTime(name, v string) (time.Time, error) {
	if v == "" {
		return time.Time{}, nil
	}

	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return time.Time{}, invalidInputError(name + " must be an RFC 3339 time")
	}

	return t, nil
}
