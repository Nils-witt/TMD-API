package domain

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
)

// The action kinds.
const (
	ActionSetMissionStatus = "set_mission_status"
	ActionUpdateMission    = "update_mission"
	ActionAddMissionTag    = "add_mission_tag"
	ActionRemoveMissionTag = "remove_mission_tag"
	ActionLoadMission      = "load_mission"
	ActionAddLogEntry      = "add_log_entry"
	ActionCreateTask       = "create_task"
	ActionSetVariable      = "set_variable"
)

// maxTaskOffsetMinutes bounds the offset of a task's time from the run
// creating it: a year.
const maxTaskOffsetMinutes = 366 * 24 * 60

// actionOutput is what every action shares: the variable its output is also
// stored in.
type actionOutput struct {
	Output string `json:"output_var,omitempty"`
}

// OutputVar implements WorkflowAction.
func (a *actionOutput) OutputVar() string { return a.Output }

func (a *actionOutput) validateOutput() error {
	if a.Output == "" {
		return nil
	}

	if err := ValidateWorkflowPath(a.Output); err != nil {
		return errWorkflowParam("output_var", err)
	}

	return nil
}

// SetMissionStatusAction sets the status of the mission. The status change
// rules of users apply (see CheckStatusChange): a closed mission stays
// closed.
type SetMissionStatusAction struct {
	actionOutput

	Mission WorkflowValue `json:"mission,omitzero"`
	Status  MissionStatus `json:"status"`
}

// Kind implements WorkflowNode.
func (*SetMissionStatusAction) Kind() string { return ActionSetMissionStatus }

// Validate implements WorkflowNode.
func (a *SetMissionStatusAction) Validate() error {
	if err := validateEntityValue(ctxKeyMission, a.Mission); err != nil {
		return err
	}

	if !a.Status.Valid() {
		return errWorkflowParam(ctxKeyStatus, fmt.Errorf("unknown mission status %q", a.Status))
	}

	if a.Status == MissionDraft {
		return errWorkflowParam(ctxKeyStatus, errors.New("a mission cannot return to draft"))
	}

	return a.validateOutput()
}

// Run implements WorkflowAction: it outputs the mission.
func (a *SetMissionStatusAction) Run(ctx context.Context, fx WorkflowEffects, wc *WorkflowContext, _ time.Time) (any, error) {
	id, err := a.Mission.ResolveID(wc)
	if err != nil {
		return nil, err
	}

	status := a.Status

	m, err := fx.UpdateMission(ctx, id, WorkflowMissionPatch{Status: &status})
	if err != nil {
		return nil, err
	}

	return MissionContext(m), nil
}

// UpdateMissionAction changes the fields of the mission that it sets, each a
// template.
type UpdateMissionAction struct {
	actionOutput

	Mission       WorkflowValue `json:"mission,omitzero"`
	OccurredEvent *string       `json:"occurred_event,omitempty"`
	ObjectName    *string       `json:"object_name,omitempty"`
	Callee        *string       `json:"callee,omitempty"`
	CalleePhone   *string       `json:"callee_phone,omitempty"`
}

// Kind implements WorkflowNode.
func (*UpdateMissionAction) Kind() string { return ActionUpdateMission }

func (a *UpdateMissionAction) fields() map[string]*string {
	return map[string]*string{
		ctxKeyOccurred: a.OccurredEvent, ctxKeyObjectName: a.ObjectName,
		ctxKeyCallee: a.Callee, ctxKeyCalleePhone: a.CalleePhone,
	}
}

// Validate implements WorkflowNode.
func (a *UpdateMissionAction) Validate() error {
	if err := validateEntityValue(ctxKeyMission, a.Mission); err != nil {
		return err
	}

	set := 0

	for name, s := range a.fields() {
		if s == nil {
			continue
		}

		set++

		if err := ValidateWorkflowTemplate(*s); err != nil {
			return errWorkflowParam(name, err)
		}
	}

	if set == 0 {
		return errors.New("it needs at least one field to set")
	}

	return a.validateOutput()
}

// Run implements WorkflowAction: it outputs the mission.
func (a *UpdateMissionAction) Run(ctx context.Context, fx WorkflowEffects, wc *WorkflowContext, _ time.Time) (any, error) {
	id, err := a.Mission.ResolveID(wc)
	if err != nil {
		return nil, err
	}

	render := func(s *string) *string {
		if s == nil {
			return nil
		}

		out := RenderWorkflowTemplate(*s, wc)

		return &out
	}

	m, err := fx.UpdateMission(ctx, id, WorkflowMissionPatch{
		OccurredEvent: render(a.OccurredEvent), ObjectName: render(a.ObjectName),
		Callee: render(a.Callee), CalleePhone: render(a.CalleePhone),
	})
	if err != nil {
		return nil, err
	}

	return MissionContext(m), nil
}

// MissionTagAction adds (ActionAddMissionTag) or removes
// (ActionRemoveMissionTag) the tag Tag, a template, to or from the mission.
type MissionTagAction struct {
	actionOutput

	kind    string
	Mission WorkflowValue `json:"mission,omitzero"`
	Tag     string        `json:"tag"`
}

// Kind implements WorkflowNode.
func (a *MissionTagAction) Kind() string { return a.kind }

// Validate implements WorkflowNode.
func (a *MissionTagAction) Validate() error {
	if err := validateEntityValue(ctxKeyMission, a.Mission); err != nil {
		return err
	}

	if err := validateRequiredTemplate("tag", a.Tag); err != nil {
		return err
	}

	return a.validateOutput()
}

// Run implements WorkflowAction: it outputs the mission.
func (a *MissionTagAction) Run(ctx context.Context, fx WorkflowEffects, wc *WorkflowContext, _ time.Time) (any, error) {
	id, err := a.Mission.ResolveID(wc)
	if err != nil {
		return nil, err
	}

	tag := strings.TrimSpace(RenderWorkflowTemplate(a.Tag, wc))
	if tag == "" {
		return nil, fmt.Errorf("%w: tag %q is empty", ErrWorkflowValue, a.Tag)
	}

	p := WorkflowMissionPatch{TagsAdd: []string{tag}}
	if a.kind == ActionRemoveMissionTag {
		p = WorkflowMissionPatch{TagsRemove: []string{tag}}
	}

	m, err := fx.UpdateMission(ctx, id, p)
	if err != nil {
		return nil, err
	}

	return MissionContext(m), nil
}

// LoadMissionAction loads the mission with the ID ID.
type LoadMissionAction struct {
	actionOutput

	ID WorkflowValue `json:"id,omitzero"`
}

// Kind implements WorkflowNode.
func (*LoadMissionAction) Kind() string { return ActionLoadMission }

// Validate implements WorkflowNode.
func (a *LoadMissionAction) Validate() error {
	if err := validateEntityValue("id", a.ID); err != nil {
		return err
	}

	return a.validateOutput()
}

// Run implements WorkflowAction: it outputs the mission.
func (a *LoadMissionAction) Run(ctx context.Context, fx WorkflowEffects, wc *WorkflowContext, _ time.Time) (any, error) {
	id, err := a.ID.ResolveID(wc)
	if err != nil {
		return nil, err
	}

	m, err := fx.Mission(ctx, id)
	if err != nil {
		return nil, err
	}

	return MissionContext(m), nil
}

// AddLogEntryAction adds an entry of the logbook type Type (a UUID, empty for
// free text) with the text Text, a template, to the logbook of the mission.
type AddLogEntryAction struct {
	actionOutput

	Mission WorkflowValue `json:"mission,omitzero"`
	Type    string        `json:"type,omitempty"`
	Text    string        `json:"text"`
}

// Kind implements WorkflowNode.
func (*AddLogEntryAction) Kind() string { return ActionAddLogEntry }

// Validate implements WorkflowNode.
func (a *AddLogEntryAction) Validate() error {
	if err := validateEntityValue(ctxKeyMission, a.Mission); err != nil {
		return err
	}

	a.Type = strings.TrimSpace(a.Type)
	if a.Type != "" {
		if _, err := uuid.Parse(a.Type); err != nil || len(a.Type) != 36 {
			return errWorkflowParam("type", errors.New("must be the ID of a logbook type"))
		}
	}

	if err := validateRequiredTemplate("text", a.Text); err != nil {
		return err
	}

	return a.validateOutput()
}

// Run implements WorkflowAction: it outputs the entry's id, type and text.
func (a *AddLogEntryAction) Run(ctx context.Context, fx WorkflowEffects, wc *WorkflowContext, _ time.Time) (any, error) {
	id, err := a.Mission.ResolveID(wc)
	if err != nil {
		return nil, err
	}

	e, err := fx.AddLogEntry(ctx, id, a.Type, RenderWorkflowTemplate(a.Text, wc))
	if err != nil {
		return nil, err
	}

	return map[string]any{ctxKeyID: e.ID, ctxKeyTypeID: e.TypeID, "text": e.Text}, nil
}

// CreateTaskAction creates a task named Name, a template, with the
// description Description, a template too, in the mission. With
// OffsetMinutes, the task is scheduled that many minutes after the run; else
// it has no time.
//
// With WebhookURL, the task is an action task executing a webhook (see
// WebhookTaskAction): WebhookURL is a template rendered when the task is
// created, WebhookBody one rendered when it is executed (with task, mission
// and execution), and WebhookHeaders and WebhookSecretHeaders hold one
// "Name: value" per line.
type CreateTaskAction struct {
	actionOutput

	Mission              WorkflowValue `json:"mission,omitzero"`
	Name                 string        `json:"name"`
	Description          string        `json:"description,omitempty"`
	OffsetMinutes        *int          `json:"offset_minutes,omitempty"`
	WebhookURL           string        `json:"webhook_url,omitempty"`
	WebhookMethod        string        `json:"webhook_method,omitempty"`
	WebhookHeaders       string        `json:"webhook_headers,omitempty"`
	WebhookSecretHeaders string        `json:"webhook_secret_headers,omitempty"`
	WebhookBody          string        `json:"webhook_body,omitempty"`
}

// webhook returns the webhook of the task, with its URL rendered in wc (nil:
// the URL as it is), or nil without one.
func (a *CreateTaskAction) webhook(wc *WorkflowContext) (*WebhookTaskAction, error) {
	if strings.TrimSpace(a.WebhookURL) == "" {
		return nil, nil
	}

	headers, err := parseWebhookHeaders(a.WebhookHeaders, false)
	if err != nil {
		return nil, errWorkflowParam("webhook_headers", err)
	}

	secret, err := parseWebhookHeaders(a.WebhookSecretHeaders, true)
	if err != nil {
		return nil, errWorkflowParam("webhook_secret_headers", err)
	}

	u := a.WebhookURL
	if wc != nil {
		u = RenderWorkflowTemplate(u, wc)
	}

	w := &WebhookTaskAction{URL: u, Method: a.WebhookMethod, Headers: append(headers, secret...), Body: a.WebhookBody}

	return w, nil
}

// parseWebhookHeaders parses one "Name: value" per line, skipping blank
// lines.
func parseWebhookHeaders(s string, secret bool) ([]TaskActionHeader, error) {
	var out []TaskActionHeader

	for line := range strings.SplitSeq(s, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}

		name, value, ok := strings.Cut(line, ":")
		if !ok {
			return nil, fmt.Errorf("line %q is not \"Name: value\"", line)
		}

		out = append(out, TaskActionHeader{Name: strings.TrimSpace(name), Value: strings.TrimSpace(value), Secret: secret})
	}

	return out, nil
}

// Kind implements WorkflowNode.
func (*CreateTaskAction) Kind() string { return ActionCreateTask }

// Validate implements WorkflowNode.
func (a *CreateTaskAction) Validate() error {
	if err := validateEntityValue(ctxKeyMission, a.Mission); err != nil {
		return err
	}

	if err := validateRequiredTemplate(ctxKeyName, a.Name); err != nil {
		return err
	}

	if a.Description != "" {
		if err := ValidateWorkflowTemplate(a.Description); err != nil {
			return errWorkflowParam(ctxKeyDescription, err)
		}
	}

	if a.OffsetMinutes != nil && (*a.OffsetMinutes < 0 || *a.OffsetMinutes > maxTaskOffsetMinutes) {
		return errWorkflowParam("offset_minutes", errors.New("must be between 0 and a year in minutes"))
	}

	if err := a.validateWebhook(); err != nil {
		return err
	}

	return a.validateOutput()
}

func (a *CreateTaskAction) validateWebhook() error {
	if strings.TrimSpace(a.WebhookURL) == "" {
		if a.WebhookMethod != "" || a.WebhookHeaders != "" || a.WebhookSecretHeaders != "" || a.WebhookBody != "" {
			return errWorkflowParam("webhook_url", errors.New("required for the other webhook parameters"))
		}

		return nil
	}

	if err := ValidateWorkflowTemplate(a.WebhookURL); err != nil {
		return errWorkflowParam("webhook_url", err)
	}

	w, err := a.webhook(nil)
	if err != nil {
		return err
	}

	if workflowTemplatePart.MatchString(w.URL) {
		// Rendered and checked when the task is created; a placeholder
		// stands in to check the rest.
		w.URL = "https://placeholder.invalid/"
	}

	if err := w.Validate(); err != nil {
		return errWorkflowParam("webhook", err)
	}

	a.WebhookMethod = w.Method

	return nil
}

// Run implements WorkflowAction: it outputs the task.
func (a *CreateTaskAction) Run(ctx context.Context, fx WorkflowEffects, wc *WorkflowContext, now time.Time) (any, error) {
	id, err := a.Mission.ResolveID(wc)
	if err != nil {
		return nil, err
	}

	var at *time.Time

	if a.OffsetMinutes != nil {
		t := now.Add(time.Duration(*a.OffsetMinutes) * time.Minute).UTC()
		at = &t
	}

	hook, err := a.webhook(wc)
	if err != nil {
		return nil, err
	}

	var action TaskAction

	if hook != nil {
		if err := hook.Validate(); err != nil {
			return nil, err
		}

		action = hook
	}

	t, err := fx.CreateTask(ctx, WorkflowTask{
		MissionID: id, Name: RenderWorkflowTemplate(a.Name, wc), Description: RenderWorkflowTemplate(a.Description, wc),
		ScheduledAt: at, Action: action,
	})
	if err != nil {
		return nil, err
	}

	return TaskContext(t), nil
}

// SetVariableAction sets the variable Name, below "vars", to Value.
type SetVariableAction struct {
	Name  string        `json:"name"`
	Value WorkflowValue `json:"value,omitzero"`
}

// Kind implements WorkflowNode.
func (*SetVariableAction) Kind() string { return ActionSetVariable }

// OutputVar implements WorkflowAction: the output is the variable.
func (a *SetVariableAction) OutputVar() string { return a.Name }

// Validate implements WorkflowNode.
func (a *SetVariableAction) Validate() error {
	if err := ValidateWorkflowPath(a.Name); err != nil {
		return errWorkflowParam(ctxKeyName, err)
	}

	if err := a.Value.Validate(); err != nil {
		return errWorkflowParam("value", err)
	}

	return nil
}

// Run implements WorkflowAction: it outputs the value.
func (a *SetVariableAction) Run(_ context.Context, _ WorkflowEffects, wc *WorkflowContext, _ time.Time) (any, error) {
	return a.Value.Resolve(wc)
}

var logEntryOutput = []string{ctxKeyID, ctxKeyTypeID, "text"}

var workflowActionTypes = withPorts(WorkflowCategoryAction,
	WorkflowNodeType{
		Kind: ActionSetMissionStatus, Label: "Set mission status",
		Description: "Sets the status of the mission, as a user would: a closed mission stays closed and becomes read-only.",
		Params: []WorkflowParamSpec{
			missionParam,
			{Name: ctxKeyStatus, Label: "Status", Type: ParamMissionStatus, Required: true, Default: string(MissionInProgress)},
			outputVarParam,
		},
		Output: missionContextPaths,
		decode: decodeNode(func() *SetMissionStatusAction {
			return &SetMissionStatusAction{Mission: RefValue("trigger.mission"), Status: MissionInProgress}
		}),
	},
	WorkflowNodeType{
		Kind: ActionUpdateMission, Label: "Update mission",
		Description: "Sets the fields given, each a template.",
		Params: []WorkflowParamSpec{
			missionParam,
			{Name: ctxKeyOccurred, Label: "Occurred event", Type: ParamTemplate},
			{Name: ctxKeyObjectName, Label: "Object", Type: ParamTemplate},
			{Name: ctxKeyCallee, Label: "Callee", Type: ParamTemplate},
			{Name: ctxKeyCalleePhone, Label: "Callee phone", Type: ParamTemplate},
			outputVarParam,
		},
		Output: missionContextPaths,
		decode: decodeNode(func() *UpdateMissionAction {
			return &UpdateMissionAction{Mission: RefValue("trigger.mission")}
		}),
	},
	WorkflowNodeType{
		Kind: ActionAddMissionTag, Label: "Add mission tag",
		Description: "Adds a tag to the mission.",
		Params: []WorkflowParamSpec{
			missionParam, {Name: "tag", Label: "Tag", Type: ParamTemplate, Required: true}, outputVarParam,
		},
		Output: missionContextPaths,
		decode: decodeNode(func() *MissionTagAction {
			return &MissionTagAction{kind: ActionAddMissionTag, Mission: RefValue("trigger.mission")}
		}),
	},
	WorkflowNodeType{
		Kind: ActionRemoveMissionTag, Label: "Remove mission tag",
		Description: "Removes a tag from the mission.",
		Params: []WorkflowParamSpec{
			missionParam, {Name: "tag", Label: "Tag", Type: ParamTemplate, Required: true}, outputVarParam,
		},
		Output: missionContextPaths,
		decode: decodeNode(func() *MissionTagAction {
			return &MissionTagAction{kind: ActionRemoveMissionTag, Mission: RefValue("trigger.mission")}
		}),
	},
	WorkflowNodeType{
		Kind: ActionLoadMission, Label: "Load mission",
		Description: "Loads the mission with the ID.",
		Params:      []WorkflowParamSpec{{Name: "id", Label: "Mission ID", Type: ParamValue, Required: true}, outputVarParam},
		Output:      slices.Clone(missionContextPaths),
		decode:      decodeNode(func() *LoadMissionAction { return &LoadMissionAction{} }),
	},
	WorkflowNodeType{
		Kind: ActionAddLogEntry, Label: "Add logbook entry",
		Description: "Adds an entry to the logbook of the mission, sent by the workflow.",
		Params: []WorkflowParamSpec{
			missionParam,
			{Name: "type", Label: "Entry type", Type: ParamLogbookType, Help: "None: free text."},
			{Name: "text", Label: "Text", Type: ParamTemplate, Required: true},
			outputVarParam,
		},
		Output: logEntryOutput,
		decode: decodeNode(func() *AddLogEntryAction {
			return &AddLogEntryAction{Mission: RefValue("trigger.mission")}
		}),
	},
	WorkflowNodeType{
		Kind: ActionCreateTask, Label: "Create task",
		Description: "Creates a task in the mission, created by the workflow.",
		Params: []WorkflowParamSpec{
			missionParam,
			{Name: ctxKeyName, Label: "Name", Type: ParamTemplate, Required: true},
			{Name: ctxKeyDescription, Label: "Description", Type: ParamTemplate},
			{
				Name: "offset_minutes", Label: "Scheduled in (minutes)", Type: ParamNumber,
				Help: "Schedules the task this many minutes after the workflow runs. None: no time.",
			},
			{
				Name: "webhook_url", Label: "Webhook URL", Type: ParamTemplate,
				Help: "Makes the task an action task: its Execute button sends this webhook, once; success marks " +
					"the task done. None: a plain task.",
			},
			{
				Name: "webhook_method", Label: "Webhook method", Type: ParamText,
				Help: "POST (default), PUT, PATCH or GET.",
			},
			{
				Name: "webhook_headers", Label: "Webhook headers", Type: ParamMultiline,
				Help: "One \"Name: value\" per line.",
			},
			{
				Name: "webhook_secret_headers", Label: "Webhook secret headers", Type: ParamMultiline,
				Help: "One \"Name: value\" per line, e.g. Authorization. Hidden on the task, but readable by " +
					"whoever can view this workflow.",
			},
			{
				Name: "webhook_body", Label: "Webhook body", Type: ParamMultiline,
				Help: "Rendered when the task is executed: {{task.name}}, {{mission.id}}, {{execution.by}}, " +
					"{{execution.at}}, … are replaced as plain text. None: task, mission and execution as JSON.",
			},
			outputVarParam,
		},
		Output: taskContextPaths,
		decode: decodeNode(func() *CreateTaskAction { return &CreateTaskAction{Mission: RefValue("trigger.mission")} }),
	},
	WorkflowNodeType{
		Kind: ActionSetVariable, Label: "Set variable",
		Description: "Sets vars.<name> to the value.",
		Params: []WorkflowParamSpec{
			{Name: ctxKeyName, Label: "Name", Type: ParamName, Required: true},
			{Name: "value", Label: "Value", Type: ParamValue},
		},
		decode: decodeNode(func() *SetVariableAction { return &SetVariableAction{} }),
	},
)
