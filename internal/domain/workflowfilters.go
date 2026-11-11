package domain

import (
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
)

// The filter kinds.
const (
	FilterCompare       = "compare"
	FilterMissionStatus = "mission_status"
	FilterMissionHasTag = "mission_has_tag"
)

// WorkflowCompareOp is how a compare filter compares its values.
type WorkflowCompareOp string

// The compare operators. Numbers and text holding numbers compare as
// numbers; other values compare as text, in the order of their bytes.
const (
	CompareEq WorkflowCompareOp = "eq"
	CompareNe WorkflowCompareOp = "ne"
	CompareLt WorkflowCompareOp = "lt"
	CompareLe WorkflowCompareOp = "le"
	CompareGt WorkflowCompareOp = "gt"
	CompareGe WorkflowCompareOp = "ge"
	// CompareIn holds if the left value is one of the list on the right.
	CompareIn    WorkflowCompareOp = "in"
	CompareNotIn WorkflowCompareOp = "not_in"
	// CompareContains holds if the left text contains the right one, or
	// the left list holds the right value.
	CompareContains WorkflowCompareOp = "contains"
	// CompareEmpty holds if the left value is null, empty text or an
	// empty list or map; the right value is not used.
	CompareEmpty    WorkflowCompareOp = "empty"
	CompareNotEmpty WorkflowCompareOp = "not_empty"
)

// workflowCompareOps are the compare operators, in the order the editor
// lists them.
var workflowCompareOps = []WorkflowCompareOp{
	CompareEq, CompareNe, CompareLt, CompareLe, CompareGt, CompareGe,
	CompareIn, CompareNotIn, CompareContains, CompareEmpty, CompareNotEmpty,
}

// WorkflowCompareOps returns the compare operators.
func WorkflowCompareOps() []WorkflowCompareOp {
	return slices.Clone(workflowCompareOps)
}

// Unary reports whether op uses the left value only.
func (op WorkflowCompareOp) Unary() bool {
	return op == CompareEmpty || op == CompareNotEmpty
}

// CompareFilter compares two values.
type CompareFilter struct {
	Left  WorkflowValue     `json:"left,omitzero"`
	Op    WorkflowCompareOp `json:"op"`
	Right WorkflowValue     `json:"right,omitzero"`
}

// Kind implements WorkflowNode.
func (*CompareFilter) Kind() string { return FilterCompare }

// Validate implements WorkflowNode.
func (f *CompareFilter) Validate() error {
	if !slices.Contains(workflowCompareOps, f.Op) {
		return fmt.Errorf("unknown operator %q", f.Op)
	}

	if err := f.Left.Validate(); err != nil {
		return errWorkflowParam("left", err)
	}

	if err := f.Right.Validate(); err != nil {
		return errWorkflowParam("right", err)
	}

	return nil
}

// Evaluate implements WorkflowFilter. A ref to a value the context does
// not have is nil, so "empty" holds for it.
func (f *CompareFilter) Evaluate(wc *WorkflowContext) (bool, error) {
	left, err := f.Left.Resolve(wc)
	if err != nil && !errors.Is(err, ErrWorkflowValue) {
		return false, err
	}

	if f.Op.Unary() {
		return isEmptyValue(left) == (f.Op == CompareEmpty), nil
	}

	right, err := f.Right.Resolve(wc)
	if err != nil && !errors.Is(err, ErrWorkflowValue) {
		return false, err
	}

	return compareValues(left, f.Op, right)
}

func compareValues(left any, op WorkflowCompareOp, right any) (bool, error) {
	switch op {
	case CompareEq:
		return looseEqual(left, right), nil
	case CompareNe:
		return !looseEqual(left, right), nil
	case CompareIn, CompareNotIn:
		list, ok := right.([]any)
		if !ok && right != nil {
			return false, fmt.Errorf("%w: %s needs a list on the right", ErrWorkflowValue, op)
		}

		in := slices.ContainsFunc(list, func(e any) bool { return looseEqual(left, e) })

		return in == (op == CompareIn), nil
	case CompareContains:
		switch l := left.(type) {
		case []any:
			return slices.ContainsFunc(l, func(e any) bool { return looseEqual(e, right) }), nil
		case nil:
			return false, nil
		default:
			return strings.Contains(workflowText(l), workflowText(right)), nil
		}
	case CompareEmpty, CompareNotEmpty:
		return isEmptyValue(left) == (op == CompareEmpty), nil
	case CompareLt, CompareLe, CompareGt, CompareGe:
		c, ok := orderValues(left, right)

		return ok && orderHolds(op, c), nil
	default:
		return false, fmt.Errorf("unknown operator %q", op)
	}
}

// orderHolds reports whether the order c of two values, as by
// strings.Compare, satisfies the order operator op.
func orderHolds(op WorkflowCompareOp, c int) bool {
	if op == CompareLt {
		return c < 0
	}

	if op == CompareLe {
		return c <= 0
	}

	if op == CompareGt {
		return c > 0
	}

	return c >= 0
}

// looseEqual reports whether a and b are equal, numbers and text holding
// the same number being equal.
func looseEqual(a, b any) bool {
	if an, ok := workflowNumber(a); ok {
		if bn, ok := workflowNumber(b); ok {
			return an == bn
		}
	}

	return reflect.DeepEqual(normalizeValue(a), normalizeValue(b))
}

// orderValues orders a and b, as numbers if both are, else as text; nil
// is ordered with nothing.
func orderValues(a, b any) (int, bool) {
	if a == nil || b == nil {
		return 0, false
	}

	if an, ok := workflowNumber(a); ok {
		if bn, ok := workflowNumber(b); ok {
			switch {
			case an < bn:
				return -1, true
			case an > bn:
				return 1, true
			default:
				return 0, true
			}
		}
	}

	return strings.Compare(workflowText(a), workflowText(b)), true
}

func isEmptyValue(v any) bool {
	switch v := v.(type) {
	case nil:
		return true
	case string:
		return v == ""
	case []any:
		return len(v) == 0
	case map[string]any:
		return len(v) == 0
	default:
		return false
	}
}

// MissionStatusFilter holds when the mission has one of Statuses.
type MissionStatusFilter struct {
	Mission  WorkflowValue   `json:"mission,omitzero"`
	Statuses []MissionStatus `json:"statuses"`
}

// Kind implements WorkflowNode.
func (*MissionStatusFilter) Kind() string { return FilterMissionStatus }

// Validate implements WorkflowNode.
func (f *MissionStatusFilter) Validate() error {
	if err := validateEntityValue(ctxKeyMission, f.Mission); err != nil {
		return err
	}

	f.Statuses = normalizeStatuses(f.Statuses)
	if len(f.Statuses) == 0 {
		return errors.New("it needs at least one mission status")
	}

	return validateMissionStatuses(f.Statuses)
}

// Evaluate implements WorkflowFilter.
func (f *MissionStatusFilter) Evaluate(wc *WorkflowContext) (bool, error) {
	m, err := f.Mission.ResolveMap(wc)
	if err != nil {
		return false, err
	}

	status, _ := m[ctxKeyStatus].(string)

	return slices.Contains(f.Statuses, MissionStatus(status)), nil
}

// MissionHasTagFilter holds when the mission has the tag Tag (a
// template).
type MissionHasTagFilter struct {
	Mission WorkflowValue `json:"mission,omitzero"`
	Tag     string        `json:"tag"`
}

// Kind implements WorkflowNode.
func (*MissionHasTagFilter) Kind() string { return FilterMissionHasTag }

// Validate implements WorkflowNode.
func (f *MissionHasTagFilter) Validate() error {
	if err := validateEntityValue(ctxKeyMission, f.Mission); err != nil {
		return err
	}

	return validateRequiredTemplate("tag", f.Tag)
}

// Evaluate implements WorkflowFilter.
func (f *MissionHasTagFilter) Evaluate(wc *WorkflowContext) (bool, error) {
	m, err := f.Mission.ResolveMap(wc)
	if err != nil {
		return false, err
	}

	tags, _ := m["tags"].([]any)
	tag := strings.TrimSpace(RenderWorkflowTemplate(f.Tag, wc))

	return slices.ContainsFunc(tags, func(t any) bool { return strings.EqualFold(workflowText(t), tag) }), nil
}

// validateEntityValue returns an error unless v, the parameter name, is
// set and valid.
func validateEntityValue(name string, v WorkflowValue) error {
	if v.IsZero() {
		return errWorkflowParam(name, errors.New("required"))
	}

	if err := v.Validate(); err != nil {
		return errWorkflowParam(name, err)
	}

	return nil
}

// validateRequiredTemplate returns an error unless the template s, the
// parameter name, is set and valid.
func validateRequiredTemplate(name, s string) error {
	if strings.TrimSpace(s) == "" {
		return errWorkflowParam(name, errors.New("required"))
	}

	if err := ValidateWorkflowTemplate(s); err != nil {
		return errWorkflowParam(name, err)
	}

	return nil
}

var workflowFilterTypes = withPorts(WorkflowCategoryFilter,
	WorkflowNodeType{
		Kind: FilterCompare, Label: "Compare",
		Description: "Compares two values: numbers as numbers, anything else as text.",
		Params: []WorkflowParamSpec{
			{Name: "left", Label: "Value", Type: ParamValue, Required: true},
			{Name: "op", Label: "Operator", Type: ParamCompareOp, Required: true, Default: string(CompareEq)},
			{Name: "right", Label: "Compared with", Type: ParamValue, Help: "Not used by empty and not empty; a list for in and not in."},
		},
		decode: decodeNode(func() *CompareFilter { return &CompareFilter{Op: CompareEq} }),
	},
	WorkflowNodeType{
		Kind: FilterMissionStatus, Label: "Mission status",
		Description: "The mission has one of the statuses.",
		Params:      []WorkflowParamSpec{missionParam, {Name: "statuses", Label: "Statuses", Type: ParamMissionStatuses, Required: true}},
		decode: decodeNode(func() *MissionStatusFilter {
			return &MissionStatusFilter{Mission: RefValue("trigger.mission")}
		}),
	},
	WorkflowNodeType{
		Kind: FilterMissionHasTag, Label: "Mission has tag",
		Description: "The mission has the tag, ignoring case.",
		Params:      []WorkflowParamSpec{missionParam, {Name: "tag", Label: "Tag", Type: ParamTemplate, Required: true}},
		decode: decodeNode(func() *MissionHasTagFilter {
			return &MissionHasTagFilter{Mission: RefValue("trigger.mission")}
		}),
	},
)
