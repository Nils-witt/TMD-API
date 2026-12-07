package domain

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

// The unit trigger kinds.
const (
	// TriggerUnitAssigned starts a workflow when a unit is assigned to a
	// mission.
	TriggerUnitAssigned = "unit_assigned"
	// TriggerLastUnitReleased starts a workflow when the last unit assigned
	// to a mission is released, closing it included.
	TriggerLastUnitReleased = "last_unit_released"
	// TriggerUnitStatusChanged starts a workflow when the FMS status of a unit
	// of the units server changes.
	TriggerUnitStatusChanged = "unit_status_changed"
)

// The unit action kinds.
const (
	// ActionReleaseUnit releases a unit from the mission it is assigned to.
	ActionReleaseUnit = "release_unit"
	// ActionSendUnitAlarm alarms a unit to a mission over the units server.
	ActionSendUnitAlarm = "send_unit_alarm"
)

// The keys of units and assignments in a workflow context.
const (
	ctxKeyUnit       = "unit"
	ctxKeyAssignment = "assignment"
	ctxKeyUnitID     = "unit_id"
)

// UnitAssignmentEvent returns the event of kind (TriggerUnitAssigned or
// TriggerLastUnitReleased) about the assignment a of mission. unit is the
// unit as the units server knows it, nil if it does not (any more).
func UnitAssignmentEvent(kind string, a MissionUnit, unit *Unit, mission Mission) WorkflowEvent {
	return WorkflowEvent{Kind: kind, Assignment: &a, Unit: unitOrSnapshot(unit, a), Mission: &mission}
}

// UnitStatusEvent returns the change c of a unit's FMS status. unit is the
// unit as the units server knows it, nil if it does not (any more);
// assignment and mission are where the unit is assigned, nil if nowhere.
func UnitStatusEvent(c UnitStatusChange, unit *Unit, assignment *MissionUnit, mission *Mission) WorkflowEvent {
	u := Unit{ID: c.UnitID, Name: c.Name, CallSign: c.CallSign}
	if unit != nil {
		u = *unit
	}

	return WorkflowEvent{
		Kind: TriggerUnitStatusChanged, Unit: &u, Assignment: assignment, Mission: mission,
		FromUnit: c.From, ToUnit: c.To, UnitAt: c.At, UnitRequest: c.Request,
	}
}

// unitOrSnapshot returns unit, else the unit as a recorded it when it was
// assigned, without a status.
func unitOrSnapshot(unit *Unit, a MissionUnit) *Unit {
	if unit != nil {
		u := *unit
		return &u
	}

	return &Unit{ID: a.UnitID, Name: a.UnitName, CallSign: a.UnitCallSign, Function: a.UnitFunction}
}

// unitContextPaths are the paths of the values in a unit as put into a
// workflow context.
var unitContextPaths = []string{ctxKeyID, ctxKeyName, "call_sign", "function", ctxKeyStatus}

// UnitContext returns u as a value of a workflow context; its status is the
// FMS code, null if unknown.
func UnitContext(u Unit) map[string]any {
	var status any
	if u.Status != nil {
		status = u.Status.Code
	}

	return map[string]any{
		ctxKeyID: u.ID, ctxKeyName: u.Name, "call_sign": u.CallSign, "function": u.Function, ctxKeyStatus: status,
	}
}

// assignmentContextPaths are the paths of the values in an assignment as put
// into a workflow context.
var assignmentContextPaths = []string{
	ctxKeyID, ctxKeyMissionID, ctxKeyUnitID, "unit_name", "unit_call_sign", "unit_function",
	"released", "released_at", "released_by", ctxKeyCreatedBy, ctxKeyCreatedAt,
}

// AssignmentContext returns a as a value of a workflow context; times are
// RFC 3339, null if not set.
func AssignmentContext(a MissionUnit) map[string]any {
	var releasedAt any
	if a.ReleasedAt != nil {
		releasedAt = formatContextTime(*a.ReleasedAt)
	}

	return map[string]any{
		ctxKeyID: a.ID, ctxKeyMissionID: a.MissionID, ctxKeyUnitID: a.UnitID, "unit_name": a.UnitName,
		"unit_call_sign": a.UnitCallSign, "unit_function": a.UnitFunction,
		"released": a.ReleasedAt != nil, "released_at": releasedAt, "released_by": a.ReleasedBy,
		ctxKeyCreatedBy: a.CreatedBy, ctxKeyCreatedAt: formatContextTime(a.CreatedAt),
	}
}

// UnitAssignmentTrigger starts a workflow on an event of its kind about an
// assignment of a unit to a mission.
type UnitAssignmentTrigger struct {
	kind string
}

// Kind implements WorkflowNode.
func (t *UnitAssignmentTrigger) Kind() string { return t.kind }

// Validate implements WorkflowNode.
func (*UnitAssignmentTrigger) Validate() error { return nil }

// Matches implements WorkflowTrigger.
func (t *UnitAssignmentTrigger) Matches(ev WorkflowEvent) bool {
	return ev.Kind == t.kind && ev.Assignment != nil && ev.Unit != nil && ev.Mission != nil
}

// Seed implements WorkflowTrigger.
func (*UnitAssignmentTrigger) Seed(ev WorkflowEvent) map[string]any {
	return map[string]any{
		ctxKeyUnit: UnitContext(*ev.Unit), ctxKeyAssignment: AssignmentContext(*ev.Assignment),
		ctxKeyMission: MissionContext(*ev.Mission),
	}
}

// UnitStatusChangedTrigger starts a workflow when the FMS status of a unit
// changes from one of FromStatuses to one of ToStatuses; any status if
// either is empty, an unknown one only then. With AssignedOnly, only units
// assigned to a mission start it.
type UnitStatusChangedTrigger struct {
	FromStatuses []int `json:"from_statuses"`
	ToStatuses   []int `json:"to_statuses"`
	AssignedOnly bool  `json:"assigned_only"`
}

// Kind implements WorkflowNode.
func (*UnitStatusChangedTrigger) Kind() string { return TriggerUnitStatusChanged }

// Validate implements WorkflowNode.
func (t *UnitStatusChangedTrigger) Validate() error {
	t.FromStatuses = normalizeCodes(t.FromStatuses)

	t.ToStatuses = normalizeCodes(t.ToStatuses)
	for _, c := range slices.Concat(t.FromStatuses, t.ToStatuses) {
		if c < MinUnitStatus || c > MaxUnitStatus {
			return fmt.Errorf("unknown FMS status %d", c)
		}
	}

	return nil
}

// Matches implements WorkflowTrigger.
func (t *UnitStatusChangedTrigger) Matches(ev WorkflowEvent) bool {
	in := func(codes []int, code *int) bool {
		return len(codes) == 0 || (code != nil && slices.Contains(codes, *code))
	}

	return ev.Kind == TriggerUnitStatusChanged && ev.Unit != nil &&
		(!t.AssignedOnly || ev.Mission != nil) && in(t.FromStatuses, ev.FromUnit) && in(t.ToStatuses, ev.ToUnit)
}

// Seed implements WorkflowTrigger: the mission and assignment only if the
// unit is assigned to one.
func (*UnitStatusChangedTrigger) Seed(ev WorkflowEvent) map[string]any {
	code := func(c *int) any {
		if c == nil {
			return nil
		}

		return *c
	}

	seed := map[string]any{
		ctxKeyUnit: UnitContext(*ev.Unit), "from": code(ev.FromUnit), "to": code(ev.ToUnit),
		"at": formatContextTime(ev.UnitAt), "request": ev.UnitRequest,
	}
	if ev.Mission != nil {
		seed[ctxKeyMission] = MissionContext(*ev.Mission)
	}

	if ev.Assignment != nil {
		seed[ctxKeyAssignment] = AssignmentContext(*ev.Assignment)
	}

	return seed
}

// normalizeCodes returns codes sorted and without duplicates.
func normalizeCodes(codes []int) []int {
	codes = slices.Clone(codes)
	slices.Sort(codes)

	return slices.Compact(codes)
}

// ReleaseUnitAction releases the unit Unit from the mission it is assigned
// to; a unit not assigned to one is an error.
type ReleaseUnitAction struct {
	actionOutput

	Unit WorkflowValue `json:"unit,omitzero"`
}

// Kind implements WorkflowNode.
func (*ReleaseUnitAction) Kind() string { return ActionReleaseUnit }

// Validate implements WorkflowNode.
func (a *ReleaseUnitAction) Validate() error {
	if err := validateEntityValue(ctxKeyUnit, a.Unit); err != nil {
		return err
	}

	return a.validateOutput()
}

// Run implements WorkflowAction: it outputs the released assignment.
func (a *ReleaseUnitAction) Run(ctx context.Context, fx WorkflowEffects, wc *WorkflowContext, _ time.Time) (any, error) {
	unitID, err := resolveUnitID(a.Unit, wc)
	if err != nil {
		return nil, err
	}

	mu, err := fx.ReleaseUnit(ctx, unitID)
	if err != nil {
		return nil, err
	}

	return AssignmentContext(mu), nil
}

// SendUnitAlarmAction alarms the unit Unit to the mission Mission over the
// units server: at the mission's coordinates, with the title Title and the
// details Details, both templates. Address, a template too, defaults to the
// mission's address. The mission's ID is the alarm's reference ID, so
// alarming a unit to the same mission again updates its alarm. A mission
// without coordinates is an error.
type SendUnitAlarmAction struct {
	actionOutput

	Unit    WorkflowValue `json:"unit,omitzero"`
	Mission WorkflowValue `json:"mission,omitzero"`
	Title   string        `json:"title"`
	Address string        `json:"address,omitempty"`
	Details string        `json:"details,omitempty"`
}

// Kind implements WorkflowNode.
func (*SendUnitAlarmAction) Kind() string { return ActionSendUnitAlarm }

// Validate implements WorkflowNode.
func (a *SendUnitAlarmAction) Validate() error {
	if err := validateEntityValue(ctxKeyUnit, a.Unit); err != nil {
		return err
	}

	if err := validateEntityValue(ctxKeyMission, a.Mission); err != nil {
		return err
	}

	if err := validateRequiredTemplate("title", a.Title); err != nil {
		return err
	}

	for name, s := range map[string]string{ctxKeyAddress: a.Address, ctxKeyDetails: a.Details} {
		if s == "" {
			continue
		}

		if err := ValidateWorkflowTemplate(s); err != nil {
			return errWorkflowParam(name, err)
		}
	}

	return a.validateOutput()
}

// Run implements WorkflowAction: it outputs the alarm.
func (a *SendUnitAlarmAction) Run(ctx context.Context, fx WorkflowEffects, wc *WorkflowContext, now time.Time) (any, error) {
	unitID, err := resolveUnitID(a.Unit, wc)
	if err != nil {
		return nil, err
	}

	missionID, err := a.Mission.ResolveID(wc)
	if err != nil {
		return nil, err
	}

	m, err := fx.Mission(ctx, missionID)
	if err != nil {
		return nil, err
	}

	c := m.Address.Coordinates
	if c == nil {
		return nil, fmt.Errorf("%w: mission %s has no coordinates to alarm the unit to", ErrWorkflowValue, m.ID)
	}

	title := strings.TrimSpace(RenderWorkflowTemplate(a.Title, wc))
	if title == "" {
		return nil, fmt.Errorf("%w: title %q is empty", ErrWorkflowValue, a.Title)
	}

	addr := m.Address.Text()
	if a.Address != "" {
		addr = RenderWorkflowTemplate(a.Address, wc)
	}

	sent, err := fx.SendUnitAlarm(ctx, UnitAlarm{
		UnitID: unitID, Lat: c.Lat, Lon: c.Lon, Title: title, Address: strings.TrimSpace(addr),
		Details: strings.TrimSpace(RenderWorkflowTemplate(a.Details, wc)), ReferenceID: m.ID, At: now.UTC(),
	})
	if err != nil {
		return nil, err
	}

	return UnitAlarmContext(sent), nil
}

// unitAlarmContextPaths are the paths of the values in an alarm as put into
// a workflow context.
var unitAlarmContextPaths = []string{
	ctxKeyID, ctxKeyUnitID, "lat", "lon", "title", ctxKeyAddress, ctxKeyDetails, "reference_id", "at",
}

// UnitAlarmContext returns a as a value of a workflow context.
func UnitAlarmContext(a UnitAlarm) map[string]any {
	return map[string]any{
		ctxKeyID: a.ID, ctxKeyUnitID: a.UnitID, "lat": a.Lat, "lon": a.Lon, "title": a.Title,
		ctxKeyAddress: a.Address, ctxKeyDetails: a.Details, "reference_id": a.ReferenceID, "at": formatContextTime(a.At),
	}
}

// resolveUnitID returns the ID of the unit v names: the ID of the units
// server as text, an assignment (its unit_id) or a unit (its id). The units
// server's IDs need not be UUIDs.
func resolveUnitID(v WorkflowValue, wc *WorkflowContext) (string, error) {
	got, err := v.Resolve(wc)
	if err != nil {
		return "", err
	}

	if m, ok := got.(map[string]any); ok {
		if id, ok := m[ctxKeyUnitID]; ok {
			got = id
		} else {
			got = m[ctxKeyID]
		}
	}

	s, ok := got.(string)
	if !ok || strings.TrimSpace(s) == "" {
		return "", fmt.Errorf("%w: %s is not a unit", ErrWorkflowValue, v.describe())
	}

	return strings.TrimSpace(s), nil
}

// The context paths seeded with a unit event's entities.
var (
	unitSeeds       = prefixPaths("trigger.unit", unitContextPaths)
	assignmentSeeds = prefixPaths("trigger.assignment", assignmentContextPaths)
)

// defaultAlarmTitle is the title of a unit alarm unless one is given.
const defaultAlarmTitle = "{{trigger.mission.occurred_event}}"

// anyFMSStatusHelp tells that no FMS status given is any status.
const anyFMSStatusHelp = "None: any status, unknown included."

func unitAssignmentTriggerType(kind, label, description string) WorkflowNodeType {
	return WorkflowNodeType{
		Kind: kind, Label: label, Description: description,
		Seeds:  slices.Concat(unitSeeds, assignmentSeeds, missionSeeds),
		decode: decodeNode(func() *UnitAssignmentTrigger { return &UnitAssignmentTrigger{kind: kind} }),
	}
}

var workflowUnitTriggerTypes = withPorts(WorkflowCategoryTrigger,
	unitAssignmentTriggerType(TriggerUnitAssigned, "Unit assigned", "A unit is assigned to a mission."),
	unitAssignmentTriggerType(TriggerLastUnitReleased, "Last unit released",
		"The last unit assigned to a mission is released, also by closing the mission. trigger.unit is the one "+
			"released last; a unit assigned again in the meantime prevents it."),
	WorkflowNodeType{
		Kind: TriggerUnitStatusChanged, Label: "Unit status changed",
		Description: "The FMS status of a unit of the units server changes. trigger.mission and trigger.assignment " +
			"are set only while the unit is assigned to a mission. Changes while the API is not connected to the " +
			"units server are seen on reconnecting; those while no instance runs workflows are missed. The " +
			"request statuses 0, 5 and 9 start it too, with trigger.request true: the unit's status stays " +
			"trigger.from, and the request waits to be acknowledged.",
		Params: []WorkflowParamSpec{
			{Name: "from_statuses", Label: "From statuses", Type: ParamFMSStatuses, Help: anyFMSStatusHelp},
			{Name: "to_statuses", Label: "To statuses", Type: ParamFMSStatuses, Help: anyFMSStatusHelp},
			{
				Name: "assigned_only", Label: "Assigned units only", Type: ParamBool,
				Help: "Only units assigned to a mission; needed to refer to trigger.mission safely.",
			},
		},
		Seeds:  slices.Concat(unitSeeds, []string{"trigger.from", "trigger.to", "trigger.at", "trigger.request"}, assignmentSeeds, missionSeeds),
		decode: decodeNode(func() *UnitStatusChangedTrigger { return &UnitStatusChangedTrigger{} }),
	},
)

var workflowUnitActionTypes = withPorts(WorkflowCategoryAction,
	WorkflowNodeType{
		Kind: ActionReleaseUnit, Label: "Release unit",
		Description: "Releases the unit from the mission it is assigned to, as a user would; a unit on no mission " +
			"is an error. Not on a closed mission, whose units are released already.",
		Params: []WorkflowParamSpec{
			{
				Name: ctxKeyUnit, Label: "Unit", Type: ParamValue, Required: true, Default: RefValue("trigger.unit"),
				Help: "The unit: a unit or assignment in the context, or the units server's ID of one.",
			},
			outputVarParam,
		},
		Output: assignmentContextPaths,
		decode: decodeNode(func() *ReleaseUnitAction { return &ReleaseUnitAction{Unit: RefValue("trigger.unit")} }),
	},
	WorkflowNodeType{
		Kind: ActionSendUnitAlarm, Label: "Send unit alarm",
		Description: "Alarms the unit to the mission over the units server: at the mission's coordinates, which it " +
			"needs, with a title, address and details. Alarming a unit to the same mission again updates its alarm.",
		Params: []WorkflowParamSpec{
			{
				Name: ctxKeyUnit, Label: "Unit", Type: ParamValue, Required: true, Default: RefValue("trigger.unit"),
				Help: "The unit: a unit or assignment in the context, or the units server's ID of one.",
			},
			missionParam,
			{Name: "title", Label: "Title", Type: ParamTemplate, Required: true, Default: defaultAlarmTitle},
			{Name: ctxKeyAddress, Label: "Address", Type: ParamTemplate, Help: "None: the mission's address."},
			{Name: ctxKeyDetails, Label: "Details", Type: ParamMultiline, Help: "A template, like the title; line breaks are kept."},
			outputVarParam,
		},
		Output: unitAlarmContextPaths,
		decode: decodeNode(func() *SendUnitAlarmAction {
			return &SendUnitAlarmAction{
				Unit: RefValue("trigger.unit"), Mission: RefValue("trigger.mission"), Title: defaultAlarmTitle,
			}
		}),
	},
)
