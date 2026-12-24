package domain

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"nilswitt.dev/tmd-api/internal/slicesx"
)

// WorkflowNode is a node of a workflow graph: a trigger, a filter or an
// action. Every node kind is a type implementing one of WorkflowTrigger,
// WorkflowFilter and WorkflowAction, registered in the catalog (see
// WorkflowNodeTypes) with its parameters.
type WorkflowNode interface {
	// Kind is the kind of the node, the key of its type in the catalog.
	Kind() string
	// Validate returns an error unless the node's parameters are valid. It
	// may normalize them.
	Validate() error
}

// WorkflowTrigger is the node a workflow starts at: it starts the workflow
// when an event it matches happens, and seeds the context of the run with
// the event.
type WorkflowTrigger interface {
	WorkflowNode
	// Matches reports whether ev starts the workflow.
	Matches(ev WorkflowEvent) bool
	// Seed returns the values of ev for the context, under "trigger".
	Seed(ev WorkflowEvent) map[string]any
}

// WorkflowFilter is a node deciding where a run goes on: its port "true" if
// it holds, "false" if not.
type WorkflowFilter interface {
	WorkflowNode
	// Evaluate reports whether the filter holds in wc.
	Evaluate(wc *WorkflowContext) (bool, error)
}

// WorkflowAction is a node doing something, through fx. Its output is
// stored in the context under "steps.<node ID>" and, if the action names
// one, under "vars.<output var>"; the run goes on at its port "next", or, if
// it fails, at its port "error" (or stops if that is not connected).
type WorkflowAction interface {
	WorkflowNode
	// Run runs the action in wc at the time now.
	Run(ctx context.Context, fx WorkflowEffects, wc *WorkflowContext, now time.Time) (any, error)
	// OutputVar is the variable the output is also stored in, empty for
	// none.
	OutputVar() string
}

// WorkflowMissionPatch is a change a workflow makes to a mission; nil fields
// are left unchanged. TagsAdd and TagsRemove add and remove single tags.
type WorkflowMissionPatch struct {
	Status        *MissionStatus
	OccurredEvent *string
	ObjectName    *string
	Callee        *string
	CalleePhone   *string
	TagsAdd       []string
	TagsRemove    []string
}

// WorkflowEffects is what actions change and read, on behalf of the workflow
// running them: changes are recorded as made by it.
type WorkflowEffects interface {
	// Mission returns the mission with the UUID id.
	Mission(ctx context.Context, id string) (Mission, error)
	// UpdateMission changes the mission with the UUID id.
	UpdateMission(ctx context.Context, id string, p WorkflowMissionPatch) (Mission, error)
	// AddLogEntry adds an entry of the logbook type typeID (empty for free
	// text) to the logbook of the mission.
	AddLogEntry(ctx context.Context, missionID, typeID, text string) (LogEntry, error)
	// CreateTask creates the task t.
	CreateTask(ctx context.Context, t WorkflowTask) (Task, error)
	// ReleaseUnit releases the unit with the units server's ID unitID from
	// the mission it is assigned to.
	ReleaseUnit(ctx context.Context, unitID string) (MissionUnit, error)
	// SendUnitNotification sends the notification n to the unit with the
	// units server's ID n.UnitID and returns it as the units server stored
	// it.
	SendUnitNotification(ctx context.Context, n UnitNotification) (UnitNotification, error)
	// MissionPatients returns every patient linked to the mission, newest
	// first.
	MissionPatients(ctx context.Context, missionID string) ([]Patient, error)
	// LinkPatient links the patient with the UUID patientID to the mission.
	LinkPatient(ctx context.Context, patientID, missionID string) (Patient, error)
}

// WorkflowTask is a task a workflow creates.
type WorkflowTask struct {
	MissionID   string
	Name        string
	Description string
	// ScheduledAt is nil for no time.
	ScheduledAt *time.Time
	// Action is nil for a plain task.
	Action TaskAction
}

// WorkflowNodeCategory is what a node is: a trigger, filter or action.
type WorkflowNodeCategory string

// The node categories.
const (
	WorkflowCategoryTrigger WorkflowNodeCategory = "trigger"
	WorkflowCategoryFilter  WorkflowNodeCategory = "filter"
	WorkflowCategoryAction  WorkflowNodeCategory = "action"
)

// The ports a node's edges leave from: a trigger's and an action's next
// node, a filter's when it holds or not, and an action's when it fails.
const (
	WorkflowPortNext  = "next"
	WorkflowPortTrue  = "true"
	WorkflowPortFalse = "false"
	WorkflowPortError = "error"
)

// Ports returns the ports of nodes of category c.
func (c WorkflowNodeCategory) Ports() []string {
	switch c {
	case WorkflowCategoryTrigger:
		return []string{WorkflowPortNext}
	case WorkflowCategoryFilter:
		return []string{WorkflowPortTrue, WorkflowPortFalse}
	case WorkflowCategoryAction:
		return []string{WorkflowPortNext, WorkflowPortError}
	default:
		return nil
	}
}

// WorkflowParamType is the type of a node parameter, telling the editor how
// to edit it.
type WorkflowParamType string

// The parameter types.
const (
	// ParamText is plain text.
	ParamText WorkflowParamType = "text"
	// ParamMultiline is plain text of several lines.
	ParamMultiline WorkflowParamType = "multiline"
	// ParamTemplate is text in which "{{path}}" is replaced by the value at
	// path.
	ParamTemplate WorkflowParamType = "template"
	// ParamBool is true or false.
	ParamBool WorkflowParamType = "bool"
	// ParamValue is a WorkflowValue: a literal, a ref or a template.
	ParamValue WorkflowParamType = "value"
	// ParamMissionStatus is a mission status, ParamMissionStatuses a list of
	// them.
	ParamMissionStatus   WorkflowParamType = "mission_status"
	ParamMissionStatuses WorkflowParamType = "mission_statuses"
	// ParamFMSStatuses is a list of FMS status codes, 0 to 9.
	ParamFMSStatuses WorkflowParamType = "fms_statuses"
	// ParamMissionNoticeKind is the kind of a MissionNotice,
	// ParamMissionNoticeFields a list of what an update changed.
	ParamMissionNoticeKind   WorkflowParamType = "mission_notice_kind"
	ParamMissionNoticeFields WorkflowParamType = "mission_notice_fields"
	// ParamLogbookType is the UUID of a logbook type; empty for free text.
	ParamLogbookType WorkflowParamType = "logbook_type"
	// ParamCompareOp is a WorkflowCompareOp.
	ParamCompareOp WorkflowParamType = "compare_op"
	// ParamName is a variable name, a path below "vars".
	ParamName WorkflowParamType = "name"
	// ParamNumber is a whole number; not given if empty.
	ParamNumber WorkflowParamType = "number"
)

// WorkflowParamSpec describes a parameter of a node kind.
type WorkflowParamSpec struct {
	Name     string            `json:"name"`
	Label    string            `json:"label"`
	Type     WorkflowParamType `json:"type"`
	Required bool              `json:"required,omitempty"`
	// Default is the value of the parameter when it is not given.
	Default any    `json:"default,omitempty"`
	Help    string `json:"help,omitempty"`
}

// WorkflowNodeType describes a node kind in the catalog.
type WorkflowNodeType struct {
	Kind        string               `json:"kind"`
	Category    WorkflowNodeCategory `json:"category"`
	Label       string               `json:"label"`
	Description string               `json:"description"`
	Ports       []string             `json:"ports"`
	Params      []WorkflowParamSpec  `json:"params"`
	// Seeds are the context paths a trigger seeds.
	Seeds []string `json:"seeds,omitempty"`
	// Output are the paths in the output of an action, relative to
	// "steps.<node ID>".
	Output []string `json:"output,omitempty"`

	decode func(params json.RawMessage) (WorkflowNode, error)
}

// decodeNode returns a decoder of the parameters of nodes of type T, starting
// from the defaults newNode returns: unknown parameters are an error.
func decodeNode[T WorkflowNode](newNode func() T) func(json.RawMessage) (WorkflowNode, error) {
	return func(params json.RawMessage) (WorkflowNode, error) {
		n := newNode()

		trimmed := bytes.TrimSpace(params)
		if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
			dec := json.NewDecoder(bytes.NewReader(params))
			dec.DisallowUnknownFields()

			if err := dec.Decode(n); err != nil {
				return nil, fmt.Errorf("%w: %s: params: %w", ErrInvalidWorkflow, n.Kind(), err)
			}
		}

		if err := n.Validate(); err != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrInvalidWorkflow, n.Kind(), err)
		}

		return n, nil
	}
}

// workflowNodeTypes is the catalog, in the order the editor lists it.
var workflowNodeTypes = slices.Concat(
	workflowTriggerTypes, workflowTaskTriggerTypes, workflowUnitTriggerTypes, workflowPatientTriggerTypes,
	workflowFilterTypes, workflowActionTypes, workflowUnitActionTypes, workflowPatientActionTypes,
)

// WorkflowNodeTypes returns the catalog of node kinds: triggers, then
// filters, then actions.
func WorkflowNodeTypes() []WorkflowNodeType {
	return slices.Clone(workflowNodeTypes)
}

// WorkflowNodeTypeOf returns the type of node kind kind.
func WorkflowNodeTypeOf(kind string) (WorkflowNodeType, bool) {
	i := slices.IndexFunc(workflowNodeTypes, func(t WorkflowNodeType) bool { return t.Kind == kind })
	if i < 0 {
		return WorkflowNodeType{}, false
	}

	return workflowNodeTypes[i], true
}

// DecodeWorkflowNode returns the node of the given kind with params.
func DecodeWorkflowNode(kind string, params json.RawMessage) (WorkflowNode, error) {
	t, ok := WorkflowNodeTypeOf(kind)
	if !ok {
		return nil, fmt.Errorf("%w: unknown node kind %q", ErrInvalidWorkflow, kind)
	}

	return t.decode(params)
}

// withPorts sets the ports of each of types from its category.
func withPorts(category WorkflowNodeCategory, types ...WorkflowNodeType) []WorkflowNodeType {
	for i := range types {
		types[i].Category = category
		types[i].Ports = category.Ports()
		// Encodes as [] rather than null, which the editor iterates.
		types[i].Params = slicesx.NonNil(types[i].Params)
	}

	return types
}

// The parameters shared by node kinds.
var (
	missionParam = WorkflowParamSpec{
		Name: ctxKeyMission, Label: "Mission", Type: ParamValue, Required: true,
		Default: RefValue("trigger.mission"), Help: "The mission, usually a ref to one in the context.",
	}
	outputVarParam = WorkflowParamSpec{
		Name: "output_var", Label: "Store output as variable", Type: ParamName,
		Help: "Also store the output under vars.<name>.",
	}
)
