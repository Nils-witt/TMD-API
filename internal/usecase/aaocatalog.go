package usecase

import (
	"context"
	"fmt"
	"math"
	"strings"

	"nilswitt.dev/tmd-api/internal/domain"
)

// UnitSnapshot is the API's mirror of the units server (UnitFeed).
type UnitSnapshot interface {
	// Units returns every known unit, by call sign, then name.
	Units() []domain.Unit
	// Connected reports whether the snapshot follows the units server.
	Connected() bool
}

// UnitVisibility tells which units the caller of ctx may see holding a
// units permission (UnitScopeService.Visible).
type UnitVisibility interface {
	Visible(ctx context.Context, perm string) (func(unitID string) bool, error)
}

// UnitTypeService manages the unit types of the AAO.
type UnitTypeService struct {
	repo UnitTypeRepository
	// units and visible are nil without a units server.
	units   UnitSnapshot
	visible UnitVisibility
}

// NewUnitTypeService creates a UnitTypeService; units and visible may be
// nil without a units server.
func NewUnitTypeService(repo UnitTypeRepository, units UnitSnapshot, visible UnitVisibility) *UnitTypeService {
	return &UnitTypeService{repo: repo, units: units, visible: visible}
}

// UnitTypePatch is a change of a unit type.
type UnitTypePatch struct {
	Name         Field[string]
	Description  Field[string]
	FunctionCode Field[string]
}

// List returns a page of unit types, newest first, and the cursor of the
// next page (empty on the last one).
func (s *UnitTypeService) List(ctx context.Context, p domain.Page) ([]domain.UnitType, string, error) {
	p, want, err := normalizePage(p)
	if err != nil {
		return nil, "", err
	}

	types, err := s.repo.List(ctx, p)
	if err != nil {
		return nil, "", fmt.Errorf("listing unit types: %w", err)
	}

	types, next := pageOf(types, want, func(t domain.UnitType) string { return t.ID })

	return types, next, nil
}

// Get returns the unit type with the UUID id.
func (s *UnitTypeService) Get(ctx context.Context, id string) (domain.UnitType, error) {
	if err := requireID(id); err != nil {
		return domain.UnitType{}, err
	}

	t, err := s.repo.Get(ctx, id)
	if err != nil {
		return domain.UnitType{}, fmt.Errorf("loading unit type %q: %w", id, err)
	}

	return t, nil
}

// Create adds a unit type. Its function code is kept exactly as given,
// because units match it exactly.
func (s *UnitTypeService) Create(ctx context.Context, t domain.UnitType) (domain.UnitType, error) {
	t = domain.UnitType{Name: strings.TrimSpace(t.Name), Description: t.Description, FunctionCode: t.FunctionCode}
	if err := validateUnitType(t); err != nil {
		return domain.UnitType{}, err
	}

	t, err := s.repo.Create(ctx, t)
	if err != nil {
		return domain.UnitType{}, fmt.Errorf("creating unit type: %w", err)
	}

	return t, nil
}

// Update changes the unit type with the UUID id.
//
//nolint:dupl // the same update flow as MapStyleService.Update, for another entity
func (s *UnitTypeService) Update(ctx context.Context, id string, p UnitTypePatch) (domain.UnitType, error) {
	if err := requireID(id); err != nil {
		return domain.UnitType{}, err
	}

	t, err := s.repo.Update(ctx, id, func(t *domain.UnitType) error {
		p.Name.apply(&t.Name)
		p.Description.apply(&t.Description)
		p.FunctionCode.apply(&t.FunctionCode)
		t.Name = strings.TrimSpace(t.Name)

		return validateUnitType(*t)
	})
	if err != nil {
		return domain.UnitType{}, fmt.Errorf("updating unit type %q: %w", id, err)
	}

	return t, nil
}

// Delete soft-deletes the unit type with the UUID id; domain.ErrConflict
// while a rule item or substitution uses it.
func (s *UnitTypeService) Delete(ctx context.Context, id string) error {
	if err := requireID(id); err != nil {
		return err
	}

	if err := s.repo.Delete(ctx, id); err != nil {
		return fmt.Errorf("deleting unit type %q: %w", id, err)
	}

	return nil
}

// Units returns the units that currently have the type with the UUID id
// (their function code equals its code) and that the caller may see with
// domain.PermissionUnitsView, by call sign, then name. Without a connected
// units server it is ErrUnitsUnavailable.
func (s *UnitTypeService) Units(ctx context.Context, id string) ([]domain.Unit, error) {
	t, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}

	if s.units == nil || s.visible == nil || !s.units.Connected() {
		return nil, ErrUnitsUnavailable
	}

	visible, err := s.visible.Visible(ctx, domain.PermissionUnitsView)
	if err != nil {
		return nil, err
	}

	out := []domain.Unit{}

	for _, u := range s.units.Units() {
		if u.Function == t.FunctionCode && visible(u.ID) {
			out = append(out, u)
		}
	}

	return out, nil
}

func validateUnitType(t domain.UnitType) error {
	if err := checkNotBlank("name", t.Name); err != nil {
		return err
	}

	if err := checkMaxLen("name", t.Name, domain.MaxUnitTypeNameLength); err != nil {
		return err
	}

	if err := checkMaxLen("description", t.Description, domain.MaxAaoDescriptionLength); err != nil {
		return err
	}

	if err := checkNotBlank("function_code", t.FunctionCode); err != nil {
		return err
	}

	return checkMaxLen("function_code", t.FunctionCode, domain.MaxFunctionCodeLength)
}

// AaoRuleService manages the AAO rules.
type AaoRuleService struct {
	repo AaoRuleRepository
}

// NewAaoRuleService creates an AaoRuleService.
func NewAaoRuleService(repo AaoRuleRepository) *AaoRuleService {
	return &AaoRuleService{repo: repo}
}

// AaoRulePatch is a change of a rule. Items, when set, replace the rule's
// items as a whole; their order sets their positions.
type AaoRulePatch struct {
	MissionTypeID Field[string]
	MaxDistanceM  Field[*int]
	Description   Field[string]
	Items         Field[[]domain.AaoRuleItem]
}

// List returns a page of rules with their items, newest first, and the
// cursor of the next page (empty on the last one).
func (s *AaoRuleService) List(ctx context.Context, p domain.Page) ([]domain.AaoRule, string, error) {
	p, want, err := normalizePage(p)
	if err != nil {
		return nil, "", err
	}

	rules, err := s.repo.List(ctx, p)
	if err != nil {
		return nil, "", fmt.Errorf("listing AAO rules: %w", err)
	}

	rules, next := pageOf(rules, want, func(r domain.AaoRule) string { return r.ID })

	return rules, next, nil
}

// Get returns the rule with the UUID id and its items.
func (s *AaoRuleService) Get(ctx context.Context, id string) (domain.AaoRule, error) {
	if err := requireID(id); err != nil {
		return domain.AaoRule{}, err
	}

	r, err := s.repo.Get(ctx, id)
	if err != nil {
		return domain.AaoRule{}, fmt.Errorf("loading AAO rule %q: %w", id, err)
	}

	return r, nil
}

// Create adds a rule for a mission type that has none. The items' order
// sets their positions.
func (s *AaoRuleService) Create(ctx context.Context, r domain.AaoRule) (domain.AaoRule, error) {
	r = domain.AaoRule{
		MissionTypeID: r.MissionTypeID, MaxDistanceM: r.MaxDistanceM, Description: r.Description,
		Items: positioned(r.Items),
	}
	if err := validateAaoRule(r); err != nil {
		return domain.AaoRule{}, err
	}

	r, err := s.repo.Create(ctx, r)
	if err != nil {
		return domain.AaoRule{}, fmt.Errorf("creating AAO rule: %w", err)
	}

	return r, nil
}

// Update changes the rule with the UUID id.
func (s *AaoRuleService) Update(ctx context.Context, id string, p AaoRulePatch) (domain.AaoRule, error) {
	if err := requireID(id); err != nil {
		return domain.AaoRule{}, err
	}

	r, err := s.repo.Update(ctx, id, func(r *domain.AaoRule) error {
		p.MissionTypeID.apply(&r.MissionTypeID)
		p.MaxDistanceM.apply(&r.MaxDistanceM)
		p.Description.apply(&r.Description)

		if p.Items.Set {
			r.Items = positioned(p.Items.Value)
		}

		return validateAaoRule(*r)
	})
	if err != nil {
		return domain.AaoRule{}, fmt.Errorf("updating AAO rule %q: %w", id, err)
	}

	return r, nil
}

// Delete soft-deletes the rule with the UUID id, its items and its own
// substitutions.
func (s *AaoRuleService) Delete(ctx context.Context, id string) error {
	if err := requireID(id); err != nil {
		return err
	}

	if err := s.repo.Delete(ctx, id); err != nil {
		return fmt.Errorf("deleting AAO rule %q: %w", id, err)
	}

	return nil
}

// positioned returns items with their index as position.
func positioned(items []domain.AaoRuleItem) []domain.AaoRuleItem {
	out := make([]domain.AaoRuleItem, len(items))
	for i, it := range items {
		out[i] = domain.AaoRuleItem{ID: it.ID, UnitTypeID: it.UnitTypeID, Count: it.Count, Position: i}
	}

	return out
}

func validateAaoRule(r domain.AaoRule) error {
	if err := checkRequiredRef("mission_type_id", r.MissionTypeID); err != nil {
		return err
	}

	if d := r.MaxDistanceM; d != nil && (*d <= 0 || *d > math.MaxInt32) {
		return fmt.Errorf("%w: max_distance_m must be a positive number of meters or null", domain.ErrInvalid)
	}

	if err := checkMaxLen("description", r.Description, domain.MaxAaoDescriptionLength); err != nil {
		return err
	}

	if len(r.Items) > domain.MaxAaoRuleItems {
		return fmt.Errorf("%w: a rule has at most %d items", domain.ErrInvalid, domain.MaxAaoRuleItems)
	}

	seen := make(map[string]bool, len(r.Items))

	for _, it := range r.Items {
		if err := checkRequiredRef("items.unit_type_id", it.UnitTypeID); err != nil {
			return err
		}

		if seen[it.UnitTypeID] {
			return fmt.Errorf("%w: the rule names unit type %q twice", domain.ErrInvalid, it.UnitTypeID)
		}

		seen[it.UnitTypeID] = true

		if it.Count < 1 || it.Count > domain.MaxAaoRuleItemCount {
			return fmt.Errorf("%w: items.count must be between 1 and %d", domain.ErrInvalid, domain.MaxAaoRuleItemCount)
		}
	}

	return nil
}

// AaoSubstitutionService manages the AAO substitutions.
type AaoSubstitutionService struct {
	repo AaoSubstitutionRepository
}

// NewAaoSubstitutionService creates an AaoSubstitutionService.
func NewAaoSubstitutionService(repo AaoSubstitutionRepository) *AaoSubstitutionService {
	return &AaoSubstitutionService{repo: repo}
}

// AaoSubstitutionPatch is a change of a substitution; an empty RuleID makes
// it global.
type AaoSubstitutionPatch struct {
	RuleID       Field[string]
	UnitTypeID   Field[string]
	SubstituteID Field[string]
	Priority     Field[int]
}

// List returns the substitutions f selects, by rule (global last), unit
// type and priority.
func (s *AaoSubstitutionService) List(ctx context.Context, f domain.AaoSubstitutionFilter) ([]domain.AaoSubstitution, error) {
	if f.RuleID != "" && !validID(f.RuleID) {
		return nil, fmt.Errorf("%w: rule must be a UUID or global", ErrInvalidFilter)
	}

	list, err := s.repo.List(ctx, f)
	if err != nil {
		return nil, fmt.Errorf("listing AAO substitutions: %w", err)
	}

	return list, nil
}

// Get returns the substitution with the UUID id.
func (s *AaoSubstitutionService) Get(ctx context.Context, id string) (domain.AaoSubstitution, error) {
	if err := requireID(id); err != nil {
		return domain.AaoSubstitution{}, err
	}

	sub, err := s.repo.Get(ctx, id)
	if err != nil {
		return domain.AaoSubstitution{}, fmt.Errorf("loading AAO substitution %q: %w", id, err)
	}

	return sub, nil
}

// Create adds a substitution.
func (s *AaoSubstitutionService) Create(ctx context.Context, sub domain.AaoSubstitution) (domain.AaoSubstitution, error) {
	sub = domain.AaoSubstitution{RuleID: sub.RuleID, UnitTypeID: sub.UnitTypeID, SubstituteID: sub.SubstituteID, Priority: sub.Priority}
	if err := validateAaoSubstitution(sub); err != nil {
		return domain.AaoSubstitution{}, err
	}

	sub, err := s.repo.Create(ctx, sub)
	if err != nil {
		return domain.AaoSubstitution{}, fmt.Errorf("creating AAO substitution: %w", err)
	}

	return sub, nil
}

// Update changes the substitution with the UUID id.
//
//nolint:dupl // the same update flow as MissionTypeService.Update, for another entity
func (s *AaoSubstitutionService) Update(ctx context.Context, id string, p AaoSubstitutionPatch) (domain.AaoSubstitution, error) {
	if err := requireID(id); err != nil {
		return domain.AaoSubstitution{}, err
	}

	sub, err := s.repo.Update(ctx, id, func(sub *domain.AaoSubstitution) error {
		p.RuleID.apply(&sub.RuleID)
		p.UnitTypeID.apply(&sub.UnitTypeID)
		p.SubstituteID.apply(&sub.SubstituteID)
		p.Priority.apply(&sub.Priority)

		return validateAaoSubstitution(*sub)
	})
	if err != nil {
		return domain.AaoSubstitution{}, fmt.Errorf("updating AAO substitution %q: %w", id, err)
	}

	return sub, nil
}

// Delete soft-deletes the substitution with the UUID id.
func (s *AaoSubstitutionService) Delete(ctx context.Context, id string) error {
	if err := requireID(id); err != nil {
		return err
	}

	if err := s.repo.Delete(ctx, id); err != nil {
		return fmt.Errorf("deleting AAO substitution %q: %w", id, err)
	}

	return nil
}

func validateAaoSubstitution(s domain.AaoSubstitution) error {
	if err := checkRef("rule_id", s.RuleID); err != nil {
		return err
	}

	if err := checkRequiredRef("unit_type_id", s.UnitTypeID); err != nil {
		return err
	}

	if err := checkRequiredRef("substitute_id", s.SubstituteID); err != nil {
		return err
	}

	if s.UnitTypeID == s.SubstituteID {
		return fmt.Errorf("%w: a unit type cannot substitute itself", domain.ErrInvalid)
	}

	if s.Priority < 0 || s.Priority > domain.MaxAaoSubstitutionPriority {
		return fmt.Errorf("%w: priority must be between 0 and %d", domain.ErrInvalid, domain.MaxAaoSubstitutionPriority)
	}

	return nil
}

// AaoSettingsService manages the AAO settings.
type AaoSettingsService struct {
	repo AaoSettingsRepository
}

// NewAaoSettingsService creates an AaoSettingsService.
func NewAaoSettingsService(repo AaoSettingsRepository) *AaoSettingsService {
	return &AaoSettingsService{repo: repo}
}

// AaoSettingsPatch is a change of the AAO settings.
type AaoSettingsPatch struct {
	ProposableStatuses Field[[]int]
}

// Get returns the AAO settings, the defaults before the first change.
func (s *AaoSettingsService) Get(ctx context.Context) (domain.AaoSettings, error) {
	settings, err := s.repo.Get(ctx)
	if err != nil {
		return domain.AaoSettings{}, fmt.Errorf("loading AAO settings: %w", err)
	}

	return settings, nil
}

// Update changes the AAO settings. The statuses are sorted and
// deduplicated; only 1-4 and 6-8 may be chosen.
func (s *AaoSettingsService) Update(ctx context.Context, p AaoSettingsPatch) (domain.AaoSettings, error) {
	settings, err := s.repo.Update(ctx, func(settings *domain.AaoSettings) error {
		if !p.ProposableStatuses.Set {
			return nil
		}

		codes, ok := domain.NormalizeProposableStatuses(p.ProposableStatuses.Value)
		if !ok {
			return fmt.Errorf("%w: proposable_statuses may hold only 1 to 4 and 6 to 8", domain.ErrInvalid)
		}

		settings.ProposableStatuses = codes

		return nil
	})
	if err != nil {
		return domain.AaoSettings{}, fmt.Errorf("updating AAO settings: %w", err)
	}

	return settings, nil
}
