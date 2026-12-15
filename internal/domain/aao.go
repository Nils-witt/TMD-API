package domain

import "slices"

// Limits of the AAO catalogs.
const (
	MaxUnitTypeNameLength      = 200
	MaxFunctionCodeLength      = 200
	MaxAaoDescriptionLength    = 2000
	MaxAaoRuleItemCount        = 999
	MaxAaoRuleItems            = 100
	MaxAaoSubstitutionPriority = 9999
)

// UnitType is a kind of unit the AAO asks for, such as "RTW". A unit has the
// type whose FunctionCode equals the function code of its tactical name
// (Unit.Function) exactly; a code belongs to at most one active type, so a
// unit has one type or none. Names are unique case-insensitively among the
// active types.
type UnitType struct {
	ID           string
	Name         string
	Description  string
	FunctionCode string
	Meta
}

// AaoRule says which unit types a mission of the mission type MissionTypeID
// needs, at most one rule per mission type. MaxDistanceM, nil for no limit,
// bounds the distance of every unit proposed for it, substitutes included.
type AaoRule struct {
	ID            string
	MissionTypeID string
	MaxDistanceM  *int
	Description   string
	// Items are sorted by Position, then ID; each unit type is in one item
	// at most.
	Items []AaoRuleItem
	Meta
}

// AaoRuleItem asks for Count units of the unit type UnitTypeID. Position is
// the order the proposal fills the items in, and the order they are shown.
type AaoRuleItem struct {
	ID         string
	UnitTypeID string
	Count      int
	Position   int
}

// AaoSubstitution lets one unit of the type SubstituteID stand in for one
// unit of the type UnitTypeID. RuleID is empty for a global substitution,
// which every rule uses after its own. Lower priorities are tried first.
type AaoSubstitution struct {
	ID           string
	RuleID       string
	UnitTypeID   string
	SubstituteID string
	Priority     int
	Meta
}

// AaoSubstitutionFilter selects substitutions: those of RuleID, or with
// Global the global ones; neither selects all.
type AaoSubstitutionFilter struct {
	RuleID string
	Global bool
}

// AaoSettings are the installation-wide settings of the AAO. Meta is zero
// before the first change.
type AaoSettings struct {
	// ProposableStatuses are the FMS statuses a unit must have to be
	// proposed, sorted.
	ProposableStatuses []int
	Meta
}

// DefaultProposableStatuses are the statuses proposed before the settings
// were changed: 1 (free on the radio) and 2 (free at the station).
func DefaultProposableStatuses() []int { return []int{1, 2} }

// IsProposableStatusCode reports whether an FMS status may be chosen as
// proposable: 1 to 4 and 6 to 8. 0, 5 and 9 are requests, not statuses.
func IsProposableStatusCode(code int) bool {
	return (code >= 1 && code <= 4) || (code >= 6 && code <= 8)
}

// ProposalStatus tells whether a proposal could be made, or why not.
type ProposalStatus string

// The proposal statuses.
const (
	ProposalOK ProposalStatus = "ok"
	// ProposalNotDispatchable: the mission is not open or in progress.
	ProposalNotDispatchable ProposalStatus = "not_dispatchable"
	// ProposalNoRule: the mission has no type, or its type no rule.
	ProposalNoRule ProposalStatus = "no_rule"
	// ProposalNoLocation: the mission has no valid coordinates.
	ProposalNoLocation ProposalStatus = "no_location"
	// ProposalUnitsUnavailable: the API does not follow a units server, or
	// is not connected to it, so it does not know which units are free.
	ProposalUnitsUnavailable ProposalStatus = "units_unavailable"
)

// Proposal is the AAO's proposal of units for a mission. Items are empty
// unless Status is ProposalOK.
type Proposal struct {
	Status ProposalStatus
	// RuleID is empty without a rule.
	RuleID string
	Items  []ProposalItem
}

// ProposalItem is what the proposal makes of one rule item.
type ProposalItem struct {
	// ItemID is the rule item's.
	ItemID   string
	UnitType UnitType
	Required int
	// Assigned are the active assignments of the mission that count for
	// the item's type; Missing is what neither they nor the proposal fill.
	Assigned int
	Missing  int
	// Proposed are units of the item's type, Substitutes units of other
	// types standing in for it.
	Proposed    []ProposedUnit
	Substitutes []ProposedUnit
	// MoreAvailable counts the further candidates of the item's type and
	// its substitutes that the proposal does not use.
	MoreAvailable int
}

// ProposedUnit is a unit the proposal offers.
type ProposedUnit struct {
	Unit     Unit
	UnitType UnitType
	// DistanceM is nil when the unit's position is unknown.
	DistanceM *float64
	// SubstituteFor is the ID of the required type the unit stands in for,
	// empty when it is of that type itself.
	SubstituteFor string
	// Level is 0 for the required type, 1 for its substitutes, 2 for
	// theirs and so on.
	Level int
}

// ProposalCandidates is a page of the further candidates of a rule item.
type ProposalCandidates struct {
	// Status is that of the proposal; Units is empty unless it is
	// ProposalOK.
	Status ProposalStatus
	Units  []ProposedUnit
	// MoreAvailable counts the candidates after this page.
	MoreAvailable int
}

// MaxAaoAssignUnits bounds the units of one AAO assignment.
const MaxAaoAssignUnits = 200

// AaoAssignment asks to assign the unit UnitID through the AAO, standing
// in for the unit type SubstituteFor (empty when it fills its own type).
type AaoAssignment struct {
	UnitID        string
	SubstituteFor string
}

// AaoAssignOutcome is what happened to one unit of an AAO assignment.
type AaoAssignOutcome string

// The outcomes of an AAO assignment.
const (
	AaoAssigned                  AaoAssignOutcome = "assigned"
	AaoAssignedAlarmFailed       AaoAssignOutcome = "assigned_alarm_failed"
	AaoAssignedAlarmNotPermitted AaoAssignOutcome = "assigned_alarm_not_permitted"
	AaoAssignFailed              AaoAssignOutcome = "failed"
)

// AaoAssignResult is the result for one unit of an AAO assignment.
type AaoAssignResult struct {
	UnitID  string
	Outcome AaoAssignOutcome
	// MissionUnit is the new assignment, unless Outcome is AaoAssignFailed.
	MissionUnit MissionUnit
	// Err is why the assignment or the alarm failed.
	Err error
}

// NormalizeProposableStatuses returns codes sorted and without duplicates,
// and whether every code may be chosen (IsProposableStatusCode).
func NormalizeProposableStatuses(codes []int) ([]int, bool) {
	out := slices.Clone(codes)
	slices.Sort(out)
	out = slices.Compact(out)

	if out == nil {
		out = []int{}
	}

	return out, !slices.ContainsFunc(out, func(c int) bool { return !IsProposableStatusCode(c) })
}
