package domain

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// ErrWorkflowValue is returned when a workflow value cannot be resolved
// from the context of a run, or does not convert to what a node needs.
var ErrWorkflowValue = errors.New("workflow value")

// WorkflowContext is the data a workflow run carries from node to node: a
// tree of JSON-like values (maps, lists, strings, float64 numbers, bools
// and nil) addressed by dotted paths, such as "trigger.mission.id" or
// "trigger.mission.tags.0". Its roots are:
//   - workflow: the workflow running (id, name);
//   - trigger: what its trigger seeded (see WorkflowTrigger.Seed);
//   - steps: the output of each action run, by node ID, and its error
//     message, if it failed, under "error";
//   - vars: the variables set by set_variable and by an action's
//     output_var.
type WorkflowContext struct {
	data map[string]any
}

// The roots of a workflow context.
const (
	WorkflowContextWorkflow = "workflow"
	WorkflowContextTrigger  = "trigger"
	WorkflowContextSteps    = "steps"
	WorkflowContextVars     = "vars"
)

// NewWorkflowContext returns the context of a run of w, seeded with
// trigger.
func NewWorkflowContext(w *Workflow, trigger map[string]any) *WorkflowContext {
	c := &WorkflowContext{data: map[string]any{
		WorkflowContextSteps: map[string]any{},
		WorkflowContextVars:  map[string]any{},
	}}

	if w != nil {
		c.data[WorkflowContextWorkflow] = map[string]any{ctxKeyID: w.ID, ctxKeyName: w.Name}
	}

	c.data[WorkflowContextTrigger] = normalizeValue(trigger)

	return c
}

// Data returns the whole context. It must not be modified.
func (c *WorkflowContext) Data() map[string]any {
	return c.data
}

// Get returns the value at path and whether there is one. A list is
// indexed by the number of the element, from 0.
func (c *WorkflowContext) Get(path string) (any, bool) {
	var cur any = c.data

	for part := range strings.SplitSeq(path, ".") {
		switch v := cur.(type) {
		case map[string]any:
			next, ok := v[part]
			if !ok {
				return nil, false
			}

			cur = next
		case []any:
			i, err := strconv.Atoi(part)
			if err != nil || i < 0 || i >= len(v) {
				return nil, false
			}

			cur = v[i]
		default:
			return nil, false
		}
	}

	return cur, true
}

// Set sets the value at path to v, creating the maps on the way. v is
// stored as JSON would decode it. Setting below a value that is not a map
// is an error.
func (c *WorkflowContext) Set(path string, v any) error {
	if err := ValidateWorkflowPath(path); err != nil {
		return err
	}

	parts := strings.Split(path, ".")
	cur := c.data

	for _, part := range parts[:len(parts)-1] {
		next, ok := cur[part]
		if !ok || next == nil {
			m := map[string]any{}
			cur[part] = m
			cur = m

			continue
		}

		m, ok := next.(map[string]any)
		if !ok {
			return fmt.Errorf("%w: cannot set %s: %s is not a map", ErrWorkflowValue, path, part)
		}

		cur = m
	}

	cur[parts[len(parts)-1]] = normalizeValue(v)

	return nil
}

// workflowPathPart is one part of a context path.
var workflowPathPart = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// ValidateWorkflowPath returns an error unless path is a dotted path of
// letters, digits, '_' and '-'.
func ValidateWorkflowPath(path string) error {
	if path == "" {
		return fmt.Errorf("%w: empty path", ErrWorkflowValue)
	}

	for part := range strings.SplitSeq(path, ".") {
		if !workflowPathPart.MatchString(part) {
			return fmt.Errorf("%w: invalid path %q", ErrWorkflowValue, path)
		}
	}

	return nil
}

// normalizeMap is normalizeValue for a map, typed so callers need no
// assertion.
func normalizeMap(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, e := range m {
		out[k] = normalizeValue(e)
	}

	return out
}

// normalizeValue returns v as JSON would decode it: maps, lists, strings,
// float64 numbers, bools and nil.
func normalizeValue(v any) any {
	switch v := v.(type) {
	case nil, string, bool, float64:
		return v
	case map[string]any:
		return normalizeMap(v)
	case []any:
		out := make([]any, len(v))
		for i, e := range v {
			out[i] = normalizeValue(e)
		}

		return out
	case int:
		return float64(v)
	default:
		raw, err := json.Marshal(v)
		if err != nil {
			return fmt.Sprint(v)
		}

		var out any
		if err := json.Unmarshal(raw, &out); err != nil {
			return fmt.Sprint(v)
		}

		return out
	}
}

// WorkflowValue is a parameter of a node: a literal Value, the value at
// the context path Ref, or the text Template with each "{{path}}" replaced
// by the value at path. At most one of Ref and Template is set; with
// neither, it is the literal Value (nil for none).
type WorkflowValue struct {
	Value    any     `json:"value,omitempty"`
	Ref      string  `json:"ref,omitempty"`
	Template *string `json:"template,omitempty"`
}

// UnmarshalJSON replaces v as a whole: decoded over a node's default (a
// ref), a literal or template given must not keep the default's ref.
// Unknown fields are an error, as for the node around it.
func (v *WorkflowValue) UnmarshalJSON(raw []byte) error {
	type plain WorkflowValue

	var p plain

	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()

	if err := dec.Decode(&p); err != nil {
		return fmt.Errorf("%w: %w", ErrWorkflowValue, err)
	}

	*v = WorkflowValue(p)

	return nil
}

// RefValue returns the value at the context path ref.
func RefValue(ref string) WorkflowValue {
	return WorkflowValue{Ref: ref}
}

// LiteralValue returns the literal v.
func LiteralValue(v any) WorkflowValue {
	return WorkflowValue{Value: normalizeValue(v)}
}

// IsZero reports whether v is the literal nil.
func (v WorkflowValue) IsZero() bool {
	return v.Ref == "" && v.Template == nil && v.Value == nil
}

// Validate returns an error unless v sets at most one of Ref and Template,
// and Ref is a valid path.
func (v WorkflowValue) Validate() error {
	switch {
	case v.Ref != "" && v.Template != nil:
		return fmt.Errorf("%w: both a ref and a template", ErrWorkflowValue)
	case v.Ref != "":
		return ValidateWorkflowPath(v.Ref)
	case v.Template != nil:
		return ValidateWorkflowTemplate(*v.Template)
	default:
		return nil
	}
}

// Resolve returns the value of v in c. A ref to a path c has no value at
// is an error.
func (v WorkflowValue) Resolve(c *WorkflowContext) (any, error) {
	switch {
	case v.Ref != "":
		got, ok := c.Get(v.Ref)
		if !ok {
			return nil, fmt.Errorf("%w: the context has no %s", ErrWorkflowValue, v.Ref)
		}

		return got, nil
	case v.Template != nil:
		return RenderWorkflowTemplate(*v.Template, c), nil
	default:
		return normalizeValue(v.Value), nil
	}
}

// ResolveString returns the value of v in c as text.
func (v WorkflowValue) ResolveString(c *WorkflowContext) (string, error) {
	got, err := v.Resolve(c)
	if err != nil {
		return "", err
	}

	return workflowText(got), nil
}

// ResolveID returns the value of v in c as an entity ID: a UUID in text, or a
// map with one under "id", such as a mission in the context.
func (v WorkflowValue) ResolveID(c *WorkflowContext) (string, error) {
	got, err := v.Resolve(c)
	if err != nil {
		return "", err
	}

	if m, ok := got.(map[string]any); ok {
		got = m[ctxKeyID]
	}

	s, ok := got.(string)
	if !ok {
		return "", fmt.Errorf("%w: %s is not an ID", ErrWorkflowValue, v.describe())
	}

	id, err := uuid.Parse(s)
	if err != nil || len(s) != 36 {
		return "", fmt.Errorf("%w: %s is not an ID", ErrWorkflowValue, v.describe())
	}

	return id.String(), nil
}

// ResolveMap returns the value of v in c, which must be a map, such as a
// mission or task in the context.
func (v WorkflowValue) ResolveMap(c *WorkflowContext) (map[string]any, error) {
	got, err := v.Resolve(c)
	if err != nil {
		return nil, err
	}

	m, ok := got.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("%w: %s is not a mission or task", ErrWorkflowValue, v.describe())
	}

	return m, nil
}

func (v WorkflowValue) describe() string {
	switch {
	case v.Ref != "":
		return v.Ref
	case v.Template != nil:
		return fmt.Sprintf("template %q", *v.Template)
	default:
		return fmt.Sprintf("%v", v.Value)
	}
}

// workflowTemplatePart is a "{{path}}" in a template.
var workflowTemplatePart = regexp.MustCompile(`\{\{\s*([^{}]*?)\s*\}\}`)

// ValidateWorkflowTemplate returns an error unless every "{{path}}" in s
// names a valid path.
func ValidateWorkflowTemplate(s string) error {
	for _, m := range workflowTemplatePart.FindAllStringSubmatch(s, -1) {
		if err := ValidateWorkflowPath(m[1]); err != nil {
			return fmt.Errorf("template %q: %w", s, err)
		}
	}

	return nil
}

// RenderWorkflowTemplate returns s with each "{{path}}" replaced by the
// value at path in c as text, empty if c has none.
func RenderWorkflowTemplate(s string, c *WorkflowContext) string {
	return workflowTemplatePart.ReplaceAllStringFunc(s, func(part string) string {
		path := workflowTemplatePart.FindStringSubmatch(part)[1]
		v, _ := c.Get(path)

		return workflowText(v)
	})
}

// workflowText returns v as text: strings as they are, whole numbers
// without a fraction, nil as empty and maps and lists as JSON.
func workflowText(v any) string {
	switch v := v.(type) {
	case nil:
		return ""
	case string:
		return v
	case bool:
		return strconv.FormatBool(v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	default:
		raw, err := json.Marshal(v)
		if err != nil {
			return fmt.Sprint(v)
		}

		return string(raw)
	}
}

// workflowNumber returns v as a number: a number, or text holding one.
func workflowNumber(v any) (float64, bool) {
	switch v := v.(type) {
	case float64:
		return v, true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)

		return f, err == nil && !math.IsNaN(f)
	default:
		return 0, false
	}
}

// The keys of the values of missions and tasks in a workflow context, and of
// the parameters of nodes that name one.
const (
	ctxKeyID          = "id"
	ctxKeyName        = "name"
	ctxKeyStatus      = "status"
	ctxKeyMission     = "mission"
	ctxKeyDescription = "description"
	ctxKeyCallee      = "callee"
	ctxKeyCalleePhone = "callee_phone"
	ctxKeyOccurred    = "occurred_event"
	ctxKeyObjectName  = "object_name"
	ctxKeyCreatedAt   = "created_at"
	ctxKeyCreatedBy   = "created_by"
	ctxKeyAddress     = "address"
	ctxKeyTypeID      = "type_id"
	ctxKeyMissionID   = "mission_id"
	ctxKeyDetails     = "details"
)

// missionContextPaths are the paths of the values in a mission as put into a
// workflow context.
var missionContextPaths = []string{
	ctxKeyID, ctxKeyOccurred, ctxKeyStatus, ctxKeyCallee, ctxKeyCalleePhone, "tags",
	ctxKeyTypeID, "type_group_id", "scope_id", "address.street", "address.house_number", "address.city",
	"address.district", "address.object_name", "address.lat", "address.lon",
	"destination.street", "destination.house_number", "destination.city", "destination.district",
	"destination.object_name", "destination.lat", "destination.lon",
	ctxKeyCreatedBy, ctxKeyCreatedAt, "updated_at",
}

// MissionContext returns m as a value of a workflow context.
func MissionContext(m Mission) map[string]any {
	tags := make([]any, len(m.Tags))
	for i, t := range m.Tags {
		tags[i] = t
	}

	return map[string]any{
		ctxKeyID: m.ID, ctxKeyOccurred: m.OccurredEvent, ctxKeyStatus: string(m.Status),
		ctxKeyCallee: m.Callee, ctxKeyCalleePhone: m.CalleePhone, "tags": tags,
		ctxKeyTypeID: m.TypeID, "type_group_id": m.TypeGroupID, "scope_id": m.ScopeID,
		ctxKeyAddress: addressContext(m.Address), "destination": addressContext(m.Destination),
		ctxKeyCreatedBy: m.CreatedBy, ctxKeyCreatedAt: formatContextTime(m.CreatedAt),
		"updated_at": formatContextTime(m.UpdatedAt),
	}
}

func addressContext(a Address) map[string]any {
	out := map[string]any{
		"street": a.Street, "house_number": a.HouseNumber, "city": a.City,
		"district": a.District, ctxKeyObjectName: a.ObjectName,
	}
	if c := a.Coordinates; c != nil {
		out["lat"], out["lon"] = c.Lat, c.Lon
	}

	return out
}

// formatContextTime returns t as RFC 3339 in UTC, as the API returns times.
func formatContextTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339Nano)
}

// prefixPaths returns paths, each prefixed with prefix and a dot, after
// prefix itself.
func prefixPaths(prefix string, paths []string) []string {
	out := make([]string, 0, len(paths)+1)

	out = append(out, prefix)
	for _, p := range paths {
		out = append(out, prefix+"."+p)
	}

	return out
}
