package usecase

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"unicode/utf8"

	"nilswitt.dev/tmd-api/internal/domain"
)

const (
	// defaultCandidateLimit and maxCandidateLimit bound a page of further
	// candidates.
	defaultCandidateLimit = 20
	maxCandidateLimit     = 100
)

// ErrNoAlarmLocation fails the alarm of a mission without coordinates: the
// units server needs a position to send the unit to.
var ErrNoAlarmLocation = errors.New("the mission has no coordinates to alarm the unit to")

// AaoUnits is what the AAO needs of the units server's mirror (UnitFeed).
type AaoUnits interface {
	UnitSnapshot
	SendNotification(ctx context.Context, n domain.UnitNotification) (domain.UnitNotification, error)
}

// AaoAssigner assigns units through the AAO (MissionUnitService).
type AaoAssigner interface {
	AssignAao(ctx context.Context, missionID, unitID, substituteFor string) (domain.MissionUnit, error)
}

// AaoServiceDeps are the dependencies of an AaoService.
type AaoServiceDeps struct {
	Missions      MissionRepository
	MissionTypes  MissionTypeRepository
	MissionUnits  MissionUnitRepository
	UnitTypes     UnitTypeRepository
	Rules         AaoRuleRepository
	Substitutions AaoSubstitutionRepository
	Settings      AaoSettingsRepository
	Assigner      AaoAssigner
	// UnitScopes, if set, limits the candidates to the units of the
	// caller's session scope, as assigning them does.
	UnitScopes UnitScopeRepository
	// Units is nil without a units server: there is no proposal then.
	Units AaoUnits
}

// AaoService proposes units for a mission by its AAO rule and assigns
// them.
type AaoService struct {
	d AaoServiceDeps
}

// NewAaoService creates an AaoService.
func NewAaoService(d AaoServiceDeps) *AaoService {
	return &AaoService{d: d}
}

// Proposal proposes units for the mission with the UUID id by the rule of
// its type. It needs read access to the mission. A mission that cannot get
// a proposal gets a status saying why, not an error.
func (s *AaoService) Proposal(ctx context.Context, missionID string) (domain.Proposal, error) {
	pl, err := s.plan(ctx, missionID)
	if err != nil {
		return domain.Proposal{}, err
	}

	if pl.status != domain.ProposalOK {
		return domain.Proposal{Status: pl.status, RuleID: pl.rule.ID}, nil
	}

	return pl.proposal(), nil
}

// Candidates returns the further candidates of the rule item itemID that
// the proposal does not use: those of its type by distance, then those of
// its substitutes in chain order. offset and limit page them; limit 0
// means the default.
func (s *AaoService) Candidates(ctx context.Context, missionID, itemID string, offset, limit int) (domain.ProposalCandidates, error) {
	if err := requireID(itemID); err != nil {
		return domain.ProposalCandidates{}, fmt.Errorf("%w: item must be a rule item ID", ErrInvalidFilter)
	}

	if offset < 0 || limit < 0 || limit > maxCandidateLimit {
		return domain.ProposalCandidates{}, fmt.Errorf("%w: offset must not be negative and limit at most %d", ErrInvalidFilter, maxCandidateLimit)
	}

	if limit == 0 {
		limit = defaultCandidateLimit
	}

	pl, err := s.plan(ctx, missionID)
	if err != nil {
		return domain.ProposalCandidates{}, err
	}

	if pl.status != domain.ProposalOK {
		return domain.ProposalCandidates{Status: pl.status, Units: []domain.ProposedUnit{}}, nil
	}

	i := slices.IndexFunc(pl.items, func(it *planItem) bool { return it.item.ID == itemID })
	if i < 0 {
		return domain.ProposalCandidates{}, fmt.Errorf("%w: rule %q has no item %q", domain.ErrNotFound, pl.rule.ID, itemID)
	}

	rest := pl.unused(pl.items[i])
	page := rest[min(offset, len(rest)):min(offset+limit, len(rest))]

	return domain.ProposalCandidates{
		Status: domain.ProposalOK, Units: slices.Clone(page), MoreAvailable: max(len(rest)-offset-limit, 0),
	}, nil
}

// Assign assigns the units to the mission with the UUID id, each marked as
// assigned through the AAO, and with alarm alarms them. The units are
// independent: one failing does not undo the others, so the result tells
// per unit what happened. It needs domain.PermissionMissionsEdit; alarming
// also needs domain.PermissionUnitsAlarm, without which the units are
// assigned and not alarmed.
func (s *AaoService) Assign(ctx context.Context, missionID string, units []domain.AaoAssignment, alarm bool) ([]domain.AaoAssignResult, error) {
	if err := requireID(missionID); err != nil {
		return nil, err
	}

	if err := checkAaoAssignments(units); err != nil {
		return nil, err
	}

	if err := requirePermission(ctx, domain.PermissionMissionsEdit); err != nil {
		return nil, err
	}

	m, err := loadReadableMission(ctx, s.d.Missions, missionID)
	if err != nil {
		return nil, err
	}

	permitted := alarm && requirePermission(ctx, domain.PermissionUnitsAlarm) == nil

	var template domain.UnitNotification
	if permitted {
		template = s.notificationOf(ctx, m, domain.UnitNotificationAlarm)
	}

	out := make([]domain.AaoAssignResult, 0, len(units))

	for _, a := range units {
		mu, err := s.d.Assigner.AssignAao(ctx, missionID, a.UnitID, a.SubstituteFor)
		if err != nil {
			out = append(out, domain.AaoAssignResult{UnitID: a.UnitID, Outcome: domain.AaoAssignFailed, Err: err})
			continue
		}

		r := domain.AaoAssignResult{UnitID: a.UnitID, Outcome: domain.AaoAssigned, MissionUnit: mu}

		switch {
		case !alarm:
		case !permitted:
			r.Outcome = domain.AaoAssignedAlarmNotPermitted
		default:
			if err := s.sendAlarm(ctx, m, template, a.UnitID); err != nil {
				r.Outcome, r.Err = domain.AaoAssignedAlarmFailed, err
			}
		}

		out = append(out, r)
	}

	return out, nil
}

// Alarm alarms the unit of the current assignment missionUnitID to its
// mission again, with the same alarm as Assign sends. It needs
// domain.PermissionUnitsAlarm and read access to the mission, which must be
// open; a released assignment is domain.ErrConflict. The units server's
// failure is returned as is, ErrUnitsUnavailable and ErrNoAlarmLocation
// among them.
func (s *AaoService) Alarm(ctx context.Context, missionUnitID string) error {
	mu, m, err := s.notifiable(ctx, missionUnitID)
	if err != nil {
		return err
	}

	return s.sendAlarm(ctx, m, s.notificationOf(ctx, m, domain.UnitNotificationAlarm), mu.UnitID)
}

// Notify tells the unit of the current assignment missionUnitID that its
// mission changed or is aborted. An update carries the mission as it is now.
// It changes neither the mission nor the assignment. It needs what Alarm
// needs, except coordinates.
func (s *AaoService) Notify(ctx context.Context, missionUnitID string, notice domain.MissionNotice) error {
	if err := notice.Normalize(); err != nil {
		return err
	}

	mu, m, err := s.notifiable(ctx, missionUnitID)
	if err != nil {
		return err
	}

	n := s.notificationOf(ctx, m, notice.Kind)

	n.Changed = notice.Changed
	if notice.Kind == domain.UnitNotificationMissionAbort {
		n.Details = notice.Reason
	}

	return s.send(ctx, n, mu.UnitID)
}

// notifiable returns the assignment missionUnitID and its mission if the
// caller may notify its unit: the assignment is current and the mission open.
func (s *AaoService) notifiable(ctx context.Context, missionUnitID string) (domain.MissionUnit, domain.Mission, error) {
	fail := func(err error) (domain.MissionUnit, domain.Mission, error) {
		return domain.MissionUnit{}, domain.Mission{}, err
	}

	if err := requireID(missionUnitID); err != nil {
		return fail(err)
	}

	if err := requirePermission(ctx, domain.PermissionUnitsAlarm); err != nil {
		return fail(err)
	}

	mu, err := s.d.MissionUnits.Get(ctx, missionUnitID)
	if err != nil {
		return fail(fmt.Errorf("loading mission unit %q: %w", missionUnitID, err))
	}

	m, err := loadReadableMission(ctx, s.d.Missions, mu.MissionID)
	if err != nil {
		return fail(err)
	}

	if err := requireOpen(m); err != nil {
		return fail(err)
	}

	if mu.ReleasedAt != nil {
		return fail(fmt.Errorf("%w: the unit is released from the mission", domain.ErrConflict))
	}

	return mu, m, nil
}

func checkAaoAssignments(units []domain.AaoAssignment) error {
	if len(units) == 0 {
		return fmt.Errorf("%w: units must name at least one unit", domain.ErrInvalid)
	}

	if len(units) > domain.MaxAaoAssignUnits {
		return fmt.Errorf("%w: at most %d units can be assigned at once", domain.ErrInvalid, domain.MaxAaoAssignUnits)
	}

	seen := make(map[string]bool, len(units))

	for _, a := range units {
		if seen[a.UnitID] {
			return fmt.Errorf("%w: unit %q is named twice", domain.ErrInvalid, a.UnitID)
		}

		seen[a.UnitID] = true
	}

	return nil
}

// notificationOf returns the notification of kind for the mission m as it is
// now, without a unit.
func (s *AaoService) notificationOf(ctx context.Context, m domain.Mission, kind domain.UnitNotificationKind) domain.UnitNotification {
	n := domain.UnitNotification{
		Kind: kind, Title: m.OccurredEvent, Address: m.Address.Text(), Details: m.OccurredEvent, ReferenceID: m.ID,
	}

	if c := m.Address.Coordinates; c != nil && c.Valid() {
		n.Coordinates = c
	}

	// The title falls back to the event, so a missing type costs the unit
	// nothing but the heading.
	if m.TypeID != "" {
		t, err := s.d.MissionTypes.Get(ctx, m.TypeID)
		switch {
		case err == nil:
			n.Title = t.Name
		case !errors.Is(err, domain.ErrNotFound):
			slog.WarnContext(ctx, "loading the mission type for a unit notification failed", "mission", m.ID, "error", err)
		}
	}

	return n
}

func (s *AaoService) sendAlarm(ctx context.Context, m domain.Mission, alarm domain.UnitNotification, unitID string) error {
	if s.d.Units == nil {
		return ErrUnitsUnavailable
	}

	if c := m.Address.Coordinates; c == nil || !c.Valid() {
		return ErrNoAlarmLocation
	}

	return s.send(ctx, alarm, unitID)
}

func (s *AaoService) send(ctx context.Context, n domain.UnitNotification, unitID string) error {
	if s.d.Units == nil {
		return ErrUnitsUnavailable
	}

	n.UnitID = unitID

	if _, err := s.d.Units.SendNotification(ctx, n); err != nil {
		return fmt.Errorf("sending unit %q the %s: %w", unitID, n.Kind, err)
	}

	return nil
}

// aaoPlan is a computed proposal. Candidates are shared by the items, so a
// unit used by one is not offered to another.
type aaoPlan struct {
	status domain.ProposalStatus
	rule   domain.AaoRule
	types  map[string]domain.UnitType
	// candidates are the free units of each type, nearest first.
	candidates map[string][]domain.ProposedUnit
	used       map[string]bool
	items      []*planItem
}

type planItem struct {
	item      domain.AaoRuleItem
	unitType  domain.UnitType
	assigned  int
	remaining int
	// chain are the substitute types, level by level.
	chain       []chainLink
	proposed    []domain.ProposedUnit
	substitutes []domain.ProposedUnit
}

type chainLink struct {
	typeID string
	level  int
}

// plan computes the proposal for the mission, or the status saying why
// there is none.
func (s *AaoService) plan(ctx context.Context, missionID string) (*aaoPlan, error) {
	if err := requireID(missionID); err != nil {
		return nil, err
	}

	m, err := loadReadableMission(ctx, s.d.Missions, missionID)
	if err != nil {
		return nil, err
	}

	if m.Status != domain.MissionOpen && m.Status != domain.MissionInProgress {
		return &aaoPlan{status: domain.ProposalNotDispatchable}, nil
	}

	if m.TypeID == "" {
		return &aaoPlan{status: domain.ProposalNoRule}, nil
	}

	rule, err := s.d.Rules.ForMissionType(ctx, m.TypeID)
	if errors.Is(err, domain.ErrNotFound) {
		return &aaoPlan{status: domain.ProposalNoRule}, nil
	}

	if err != nil {
		return nil, fmt.Errorf("loading the AAO rule of mission type %q: %w", m.TypeID, err)
	}

	at := m.Address.Coordinates
	if at == nil || !at.Valid() {
		return &aaoPlan{status: domain.ProposalNoLocation, rule: rule}, nil
	}

	if s.d.Units == nil || !s.d.Units.Connected() {
		return &aaoPlan{status: domain.ProposalUnitsUnavailable, rule: rule}, nil
	}

	in, err := s.load(ctx, rule, m)
	if err != nil {
		return nil, err
	}

	in.at = *at

	pl := in.plan()
	pl.fill()

	return pl, nil
}

// aaoInput is what a proposal is computed from.
type aaoInput struct {
	rule     domain.AaoRule
	at       domain.Coordinates
	types    []domain.UnitType
	subs     []domain.AaoSubstitution
	settings domain.AaoSettings
	units    []domain.Unit
	// onMission are the mission's active assignments, busy the units
	// assigned to any mission.
	onMission []domain.MissionUnit
	busy      []string
	// inScope is nil when every unit is in the caller's scope.
	inScope func(unitID string) bool
}

func (s *AaoService) load(ctx context.Context, rule domain.AaoRule, m domain.Mission) (aaoInput, error) {
	in := aaoInput{rule: rule, units: s.d.Units.Units()}

	var err error

	if in.types, err = s.d.UnitTypes.All(ctx); err != nil {
		return aaoInput{}, fmt.Errorf("loading unit types: %w", err)
	}

	own, err := s.d.Substitutions.List(ctx, domain.AaoSubstitutionFilter{RuleID: rule.ID})
	if err != nil {
		return aaoInput{}, fmt.Errorf("loading the substitutions of AAO rule %q: %w", rule.ID, err)
	}

	global, err := s.d.Substitutions.List(ctx, domain.AaoSubstitutionFilter{Global: true})
	if err != nil {
		return aaoInput{}, fmt.Errorf("loading the global substitutions: %w", err)
	}

	in.subs = slices.Concat(own, global)

	if in.settings, err = s.d.Settings.Get(ctx); err != nil {
		return aaoInput{}, fmt.Errorf("loading AAO settings: %w", err)
	}

	if in.onMission, err = s.d.MissionUnits.ActiveOfMission(ctx, m.ID); err != nil {
		return aaoInput{}, fmt.Errorf("loading the units of mission %q: %w", m.ID, err)
	}

	if in.busy, err = s.d.MissionUnits.AssignedUnitIDs(ctx); err != nil {
		return aaoInput{}, fmt.Errorf("loading assigned units: %w", err)
	}

	if _, restricted := domain.ScopeFrom(ctx); restricted && s.d.UnitScopes != nil {
		scopes, err := s.d.UnitScopes.Scopes(ctx)
		if err != nil {
			return aaoInput{}, fmt.Errorf("loading unit scopes: %w", err)
		}

		in.inScope = func(unitID string) bool { return domain.InScope(ctx, scopes[unitID]) }
	}

	return in, nil
}

// plan classifies the units and counts what the mission has; fill then
// proposes.
func (in aaoInput) plan() *aaoPlan {
	pl := &aaoPlan{
		status: domain.ProposalOK, rule: in.rule,
		types:      make(map[string]domain.UnitType, len(in.types)),
		candidates: map[string][]domain.ProposedUnit{},
		used:       map[string]bool{},
	}

	byCode := make(map[string]domain.UnitType, len(in.types))
	for _, t := range in.types {
		pl.types[t.ID] = t
		byCode[t.FunctionCode] = t
	}

	assigned := assignedByType(in.onMission, byCode)

	busy := make(map[string]bool, len(in.busy))
	for _, id := range in.busy {
		busy[id] = true
	}

	for _, u := range in.units {
		if c, ok := in.candidate(u, byCode, busy); ok {
			pl.candidates[c.UnitType.ID] = append(pl.candidates[c.UnitType.ID], c)
		}
	}

	for _, cs := range pl.candidates {
		slices.SortFunc(cs, compareCandidates)
	}

	items := slices.Clone(in.rule.Items)
	slices.SortStableFunc(items, func(a, b domain.AaoRuleItem) int { return cmp.Compare(a.Position, b.Position) })

	for _, it := range items {
		t, ok := pl.types[it.UnitTypeID]
		if !ok {
			t = domain.UnitType{ID: it.UnitTypeID}
		}

		pl.items = append(pl.items, &planItem{
			item: it, unitType: t, assigned: assigned[it.UnitTypeID],
			remaining: max(it.Count-assigned[it.UnitTypeID], 0),
			chain:     substituteChain(in.subs, in.rule.ID, it.UnitTypeID),
		})
	}

	return pl
}

// assignedByType counts the units on the mission per unit type: one the
// AAO assigned as a substitute for the type it stood in for, any other for
// the type of the function code saved at its assignment.
func assignedByType(onMission []domain.MissionUnit, byCode map[string]domain.UnitType) map[string]int {
	assigned := map[string]int{}

	for _, mu := range onMission {
		if mu.AaoSubstitutes != "" {
			assigned[mu.AaoSubstitutes]++
		} else if t, ok := byCode[mu.UnitFunction]; ok {
			assigned[t.ID]++
		}
	}

	return assigned
}

// candidate makes u a candidate, unless it has no type, is busy, has no
// proposable status, is outside the caller's scope or beyond the rule's
// max distance.
func (in aaoInput) candidate(u domain.Unit, byCode map[string]domain.UnitType, busy map[string]bool) (domain.ProposedUnit, bool) {
	t, ok := byCode[u.Function]
	if !ok || u.Function == "" || busy[u.ID] || u.Status == nil ||
		!slices.Contains(in.settings.ProposableStatuses, u.Status.Code) ||
		(in.inScope != nil && !in.inScope(u.ID)) {
		return domain.ProposedUnit{}, false
	}

	c := domain.ProposedUnit{Unit: u, UnitType: t}

	if p := u.Position; p != nil {
		d := domain.DistanceM(in.at, domain.Coordinates{Lat: p.Lat, Lon: p.Lon})
		if in.rule.MaxDistanceM != nil && d > float64(*in.rule.MaxDistanceM) {
			return domain.ProposedUnit{}, false
		}

		c.DistanceM = &d
	}

	return c, true
}

// fill proposes the units: every item from its own type first, then the
// items still short from their substitutes, so that a substitute never
// takes a unit another item needs as its own type.
func (pl *aaoPlan) fill() {
	for _, it := range pl.items {
		it.proposed = pl.take(it.item.UnitTypeID, "", 0, &it.remaining)
	}

	for _, it := range pl.items {
		for _, l := range it.chain {
			if it.remaining == 0 {
				break
			}

			it.substitutes = append(it.substitutes, pl.take(l.typeID, it.item.UnitTypeID, l.level, &it.remaining)...)
		}
	}
}

// take marks up to *n unused candidates of the type typeID as used,
// standing in for substituteFor at level, and counts them off *n.
func (pl *aaoPlan) take(typeID, substituteFor string, level int, n *int) []domain.ProposedUnit {
	out := []domain.ProposedUnit{}

	for _, c := range pl.candidates[typeID] {
		if *n == 0 {
			break
		}

		if pl.used[c.Unit.ID] {
			continue
		}

		pl.used[c.Unit.ID] = true
		*n--

		c.SubstituteFor, c.Level = substituteFor, level
		out = append(out, c)
	}

	return out
}

// unused returns the candidates of it's type, then of its substitutes in
// chain order, that the proposal does not use.
func (pl *aaoPlan) unused(it *planItem) []domain.ProposedUnit {
	out := []domain.ProposedUnit{}
	links := slices.Concat([]chainLink{{typeID: it.item.UnitTypeID}}, it.chain)

	for _, l := range links {
		for _, c := range pl.candidates[l.typeID] {
			if pl.used[c.Unit.ID] {
				continue
			}

			if l.level > 0 {
				c.SubstituteFor, c.Level = it.item.UnitTypeID, l.level
			}

			out = append(out, c)
		}
	}

	return out
}

func (pl *aaoPlan) proposal() domain.Proposal {
	p := domain.Proposal{Status: domain.ProposalOK, RuleID: pl.rule.ID, Items: make([]domain.ProposalItem, 0, len(pl.items))}

	for _, it := range pl.items {
		p.Items = append(p.Items, domain.ProposalItem{
			ItemID: it.item.ID, UnitType: it.unitType, Required: it.item.Count,
			Assigned: it.assigned, Missing: it.remaining,
			Proposed: it.proposed, Substitutes: it.substitutes,
			MoreAvailable: len(pl.unused(it)),
		})
	}

	return p
}

// substituteChain returns the substitutes of the type typeID breadth-first:
// its own (the rule's by priority, then the global ones), then theirs, and
// so on. Each type comes once, so cycles end.
func substituteChain(subs []domain.AaoSubstitution, ruleID, typeID string) []chainLink {
	seen := map[string]bool{typeID: true}
	level := []string{typeID}

	var out []chainLink

	for depth := 1; len(level) > 0; depth++ {
		var next []string

		for _, from := range level {
			for _, s := range substitutionsOf(subs, ruleID, from) {
				if seen[s.SubstituteID] {
					continue
				}

				seen[s.SubstituteID] = true
				next = append(next, s.SubstituteID)
				out = append(out, chainLink{typeID: s.SubstituteID, level: depth})
			}
		}

		level = next
	}

	return out
}

// substitutionsOf returns the substitutions for the unit type typeID: the
// rule's own by priority, then the global ones by priority.
func substitutionsOf(subs []domain.AaoSubstitution, ruleID, typeID string) []domain.AaoSubstitution {
	var own, global []domain.AaoSubstitution

	for _, s := range subs {
		switch {
		case s.UnitTypeID != typeID:
		case s.RuleID == "":
			global = append(global, s)
		case s.RuleID == ruleID:
			own = append(own, s)
		}
	}

	byPriority := func(a, b domain.AaoSubstitution) int {
		return cmp.Or(cmp.Compare(a.Priority, b.Priority), strings.Compare(a.ID, b.ID))
	}
	slices.SortFunc(own, byPriority)
	slices.SortFunc(global, byPriority)

	return append(own, global...)
}

// compareCandidates orders candidates nearest first, those without a
// position last, and ties by call sign (else name) as people count.
func compareCandidates(a, b domain.ProposedUnit) int {
	switch {
	case a.DistanceM != nil && b.DistanceM != nil:
		if c := cmp.Compare(*a.DistanceM, *b.DistanceM); c != 0 {
			return c
		}
	case a.DistanceM != nil:
		return -1
	case b.DistanceM != nil:
		return 1
	}

	return cmp.Or(compareNatural(unitLabel(a.Unit), unitLabel(b.Unit)), strings.Compare(a.Unit.ID, b.Unit.ID))
}

func unitLabel(u domain.Unit) string {
	if u.CallSign != "" {
		return u.CallSign
	}

	return u.Name
}

// compareNatural compares a and b case-insensitively, runs of digits by
// their number, so that "12/83-2" comes before "12/83-10".
func compareNatural(a, b string) int {
	a, b = strings.ToLower(a), strings.ToLower(b)

	for a != "" && b != "" {
		da, db := leadingDigits(a), leadingDigits(b)
		if da != "" && db != "" {
			na, nb := strings.TrimLeft(da, "0"), strings.TrimLeft(db, "0")
			if c := cmp.Or(cmp.Compare(len(na), len(nb)), strings.Compare(na, nb)); c != 0 {
				return c
			}

			a, b = a[len(da):], b[len(db):]

			continue
		}

		ra, na := utf8.DecodeRuneInString(a)
		rb, nb := utf8.DecodeRuneInString(b)

		if ra != rb {
			return cmp.Compare(ra, rb)
		}

		a, b = a[na:], b[nb:]
	}

	return cmp.Compare(len(a), len(b))
}

func leadingDigits(s string) string {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}

	return s[:i]
}
