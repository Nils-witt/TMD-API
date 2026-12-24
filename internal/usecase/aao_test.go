package usecase_test

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/usecase"
)

const (
	aaoMission     = "00000000-0000-7000-8000-000000000001"
	aaoMissionType = "00000000-0000-7000-8000-000000000002"
	aaoRule        = "00000000-0000-7000-8000-000000000003"
	aaoItemRTW     = "00000000-0000-7000-8000-000000000004"
	aaoItemNEF     = "00000000-0000-7000-8000-000000000005"
	typeRTW        = "00000000-0000-7000-8000-0000000000a1"
	typeKTW        = "00000000-0000-7000-8000-0000000000a2"
	typeNEF        = "00000000-0000-7000-8000-0000000000a3"
	typeHLF        = "00000000-0000-7000-8000-0000000000a4"
	otherRule      = "00000000-0000-7000-8000-0000000000b1"
	aaoAssignment  = "00000000-0000-7000-8000-0000000000c1"
)

// aaoTypes are the unit types of the tests, by ID.
var aaoTypes = map[string]domain.UnitType{
	typeRTW: {ID: typeRTW, Name: "RTW", FunctionCode: "83"},
	typeKTW: {ID: typeKTW, Name: "KTW", FunctionCode: "85"},
	typeNEF: {ID: typeNEF, Name: "NEF", FunctionCode: "82"},
	typeHLF: {ID: typeHLF, Name: "HLF", FunctionCode: "46"},
}

// aaoAt is where the test mission takes place.
var aaoAt = domain.Coordinates{Lat: 50, Lon: 7}

// aaoFixture is the world a test proposes in; newAaoFixture fills the
// defaults: an open mission with a rule asking for two RTW and one NEF.
type aaoFixture struct {
	mission   domain.Mission
	typeName  string
	rule      *domain.AaoRule
	subs      []domain.AaoSubstitution
	statuses  []int
	units     []domain.Unit
	onMission []domain.MissionUnit
	busy      []string
	scopes    map[string]string
	noUnits   bool
	offline   bool

	alarms   []domain.UnitNotification
	alarmErr error
	assigned []domain.AaoAssignment
	// assignErr fails assigning the units it names.
	assignErr map[string]error
}

func newAaoFixture() *aaoFixture {
	return &aaoFixture{
		mission: domain.Mission{
			ID: aaoMission, OccurredEvent: "Fall on stairs", Status: domain.MissionOpen, TypeID: aaoMissionType,
			Address: domain.Address{Street: "Main St", HouseNumber: "1", City: "Bonn", Coordinates: &aaoAt},
		},
		typeName: "Medical emergency",
		rule: &domain.AaoRule{ID: aaoRule, MissionTypeID: aaoMissionType, Items: []domain.AaoRuleItem{
			{ID: aaoItemNEF, UnitTypeID: typeNEF, Count: 1, Position: 1},
			{ID: aaoItemRTW, UnitTypeID: typeRTW, Count: 2, Position: 0},
		}},
		statuses: domain.DefaultProposableStatuses(),
	}
}

// aaoUnit is a unit of the function code with FMS status 2, northKM
// kilometres north of the mission; a negative northKM means no position.
func aaoUnit(id, code string, northKM float64) domain.Unit {
	u := domain.Unit{ID: id, Name: id, CallSign: id, Function: code, Status: &domain.UnitStatus{Code: 2}}
	if northKM >= 0 {
		u.Position = &domain.UnitPosition{Lat: aaoAt.Lat + northKM/111.2, Lon: aaoAt.Lon}
	}

	return u
}

func withStatus(u domain.Unit, code int) domain.Unit {
	u.Status = &domain.UnitStatus{Code: code}
	return u
}

func globalSub(from, to string, priority int) domain.AaoSubstitution {
	return domain.AaoSubstitution{ID: fmt.Sprintf("g-%s-%s", from[len(from)-2:], to[len(to)-2:]), UnitTypeID: from, SubstituteID: to, Priority: priority}
}

func ruleSub(rule, from, to string, priority int) domain.AaoSubstitution {
	s := globalSub(from, to, priority)
	s.ID, s.RuleID = "r"+s.ID, rule

	return s
}

func (f *aaoFixture) service() *usecase.AaoService {
	d := usecase.AaoServiceDeps{
		Missions:      aaoMissions{f: f},
		MissionTypes:  aaoMissionTypes{f: f},
		MissionUnits:  aaoMissionUnits{f: f},
		UnitTypes:     aaoUnitTypes{},
		Rules:         aaoRules{f: f},
		Substitutions: aaoSubs{f: f},
		Settings:      aaoSettings{f: f},
		Assigner:      aaoAssigner{f},
	}
	if f.scopes != nil {
		d.UnitScopes = aaoScopes{f: f}
	}

	if !f.noUnits {
		d.Units = aaoUnits{f}
	}

	return usecase.NewAaoService(d)
}

type aaoMissions struct {
	usecase.MissionRepository

	f *aaoFixture
}

func (r aaoMissions) Get(_ context.Context, id string) (domain.Mission, error) {
	if id != r.f.mission.ID {
		return domain.Mission{}, domain.ErrNotFound
	}

	return r.f.mission, nil
}

type aaoMissionTypes struct {
	usecase.MissionTypeRepository

	f *aaoFixture
}

func (r aaoMissionTypes) Get(_ context.Context, id string) (domain.MissionType, error) {
	if id != aaoMissionType {
		return domain.MissionType{}, domain.ErrNotFound
	}

	return domain.MissionType{ID: id, Name: r.f.typeName}, nil
}

type aaoMissionUnits struct {
	usecase.MissionUnitRepository

	f *aaoFixture
}

func (r aaoMissionUnits) ActiveOfMission(context.Context, string) ([]domain.MissionUnit, error) {
	return r.f.onMission, nil
}

// Get finds the assignment among onMission by ID, released ones included.
func (r aaoMissionUnits) Get(_ context.Context, id string) (domain.MissionUnit, error) {
	for _, mu := range r.f.onMission {
		if mu.ID == id {
			return mu, nil
		}
	}

	return domain.MissionUnit{}, domain.ErrNotFound
}

func (r aaoMissionUnits) AssignedUnitIDs(context.Context) ([]string, error) {
	return r.f.busy, nil
}

type aaoUnitTypes struct {
	usecase.UnitTypeRepository
}

func (aaoUnitTypes) All(context.Context) ([]domain.UnitType, error) {
	out := make([]domain.UnitType, 0, len(aaoTypes))
	for _, t := range aaoTypes {
		out = append(out, t)
	}

	return out, nil
}

type aaoRules struct {
	usecase.AaoRuleRepository

	f *aaoFixture
}

func (r aaoRules) ForMissionType(_ context.Context, id string) (domain.AaoRule, error) {
	if r.f.rule == nil || r.f.rule.MissionTypeID != id {
		return domain.AaoRule{}, domain.ErrNotFound
	}

	return *r.f.rule, nil
}

type aaoSubs struct {
	usecase.AaoSubstitutionRepository

	f *aaoFixture
}

func (r aaoSubs) List(_ context.Context, filter domain.AaoSubstitutionFilter) ([]domain.AaoSubstitution, error) {
	var out []domain.AaoSubstitution

	for _, s := range r.f.subs {
		if (filter.RuleID == "" || s.RuleID == filter.RuleID) && (!filter.Global || s.RuleID == "") {
			out = append(out, s)
		}
	}

	return out, nil
}

type aaoSettings struct {
	usecase.AaoSettingsRepository

	f *aaoFixture
}

func (r aaoSettings) Get(context.Context) (domain.AaoSettings, error) {
	return domain.AaoSettings{ProposableStatuses: r.f.statuses}, nil
}

type aaoScopes struct {
	usecase.UnitScopeRepository

	f *aaoFixture
}

func (r aaoScopes) Scopes(context.Context) (map[string]string, error) { return r.f.scopes, nil }

type aaoUnits struct {
	f *aaoFixture
}

func (u aaoUnits) Units() []domain.Unit { return u.f.units }
func (u aaoUnits) Connected() bool      { return !u.f.offline }

func (u aaoUnits) SendNotification(_ context.Context, a domain.UnitNotification) (domain.UnitNotification, error) {
	if u.f.alarmErr != nil {
		return domain.UnitNotification{}, u.f.alarmErr
	}

	u.f.alarms = append(u.f.alarms, a)

	return a, nil
}

type aaoAssigner struct {
	f *aaoFixture
}

func (a aaoAssigner) AssignAao(_ context.Context, missionID, unitID, substituteFor string) (domain.MissionUnit, error) {
	if err := a.f.assignErr[unitID]; err != nil {
		return domain.MissionUnit{}, err
	}

	a.f.assigned = append(a.f.assigned, domain.AaoAssignment{UnitID: unitID, SubstituteFor: substituteFor})

	return domain.MissionUnit{MissionID: missionID, UnitID: unitID, AaoAssigned: true, AaoSubstitutes: substituteFor}, nil
}

// dispatcher is the context of a Global session that may view and edit
// missions and alarm units.
// nefMissing is the NEF item of a proposal that found no NEF.
const nefMissing = "NEF 1 assigned 0 missing 1 [] subs [] more 0"

// as returns a func making the context of a session in scope holding perms,
// for test tables, which must not hold a context.
func as(scope string, perms ...string) func() context.Context {
	return func() context.Context { return inScope(scope, perms...) }
}

func dispatcher() context.Context {
	return inScope("", domain.PermissionMissionsView, domain.PermissionMissionsEdit, domain.PermissionUnitsAlarm)
}

// summary renders an item as "RTW 2 assigned 1 missing 0 [a b] subs [c<KTW/1] more 3".
func summary(it domain.ProposalItem) string {
	ids := func(us []domain.ProposedUnit) string {
		out := make([]string, len(us))
		for i, u := range us {
			out[i] = u.Unit.ID
			if u.SubstituteFor != "" {
				out[i] += fmt.Sprintf("<%s/%d", aaoTypes[u.SubstituteFor].Name, u.Level)
			}
		}

		return strings.Join(out, " ")
	}

	return fmt.Sprintf("%s %d assigned %d missing %d [%s] subs [%s] more %d",
		it.UnitType.Name, it.Required, it.Assigned, it.Missing, ids(it.Proposed), ids(it.Substitutes), it.MoreAvailable)
}

func TestAaoProposal(t *testing.T) {
	t.Parallel()

	maxDistance := 2500

	tests := []struct {
		name    string
		setup   func(f *aaoFixture)
		session func() context.Context
		want    []string
	}{
		{
			name: "nearest units of each type, items by position",
			setup: func(f *aaoFixture) {
				f.units = []domain.Unit{aaoUnit("r1", "83", 1), aaoUnit("r2", "83", 3), aaoUnit("r3", "83", 2), aaoUnit("n1", "82", 5)}
			},
			want: []string{
				"RTW 2 assigned 0 missing 0 [r1 r3] subs [] more 1",
				"NEF 1 assigned 0 missing 0 [n1] subs [] more 0",
			},
		},
		{
			name: "only proposable statuses, free units of a type",
			setup: func(f *aaoFixture) {
				f.statuses = []int{2}
				f.busy = []string{"r1"}
				f.units = []domain.Unit{
					aaoUnit("r1", "83", 1), withStatus(aaoUnit("r2", "83", 1), 1), withStatus(aaoUnit("r3", "83", 1), 3),
					aaoUnit("r4", "83", 4), aaoUnit("x1", "", 1), aaoUnit("x2", "99", 1),
					{ID: "r5", Function: "83", Position: &domain.UnitPosition{Lat: 50, Lon: 7}},
				}
			},
			want: []string{
				"RTW 2 assigned 0 missing 1 [r4] subs [] more 0",
				nefMissing,
			},
		},
		{
			name: "units on the mission count, AAO substitutes for the type they stood in for",
			setup: func(f *aaoFixture) {
				f.onMission = []domain.MissionUnit{
					{UnitID: "k0", UnitFunction: "85", AaoAssigned: true, AaoSubstitutes: typeRTW},
					{UnitID: "n0", UnitFunction: "82"},
					{UnitID: "k1", UnitFunction: "85"},
				}
				f.units = []domain.Unit{aaoUnit("r1", "83", 1), aaoUnit("r2", "83", 2)}
			},
			want: []string{
				"RTW 2 assigned 1 missing 0 [r1] subs [] more 1",
				"NEF 1 assigned 1 missing 0 [] subs [] more 0",
			},
		},
		{
			name: "substitutes: the rule's own before the global ones, by priority",
			setup: func(f *aaoFixture) {
				f.subs = []domain.AaoSubstitution{
					globalSub(typeRTW, typeKTW, 0),
					ruleSub(aaoRule, typeRTW, typeHLF, 5),
					ruleSub(otherRule, typeRTW, typeNEF, 0),
				}
				f.units = []domain.Unit{aaoUnit("k1", "85", 1), aaoUnit("h1", "46", 9)}
			},
			want: []string{
				"RTW 2 assigned 0 missing 0 [] subs [h1<RTW/1 k1<RTW/1] more 0",
				nefMissing,
			},
		},
		{
			name: "chained substitutes level by level, cycles end",
			setup: func(f *aaoFixture) {
				f.subs = []domain.AaoSubstitution{
					globalSub(typeRTW, typeKTW, 0), globalSub(typeKTW, typeHLF, 0), globalSub(typeHLF, typeRTW, 0),
				}
				f.units = []domain.Unit{aaoUnit("h1", "46", 1), aaoUnit("k1", "85", 9)}
			},
			want: []string{
				"RTW 2 assigned 0 missing 0 [] subs [k1<RTW/1 h1<RTW/2] more 0",
				nefMissing,
			},
		},
		{
			name: "direct filling before substitution",
			setup: func(f *aaoFixture) {
				f.subs = []domain.AaoSubstitution{globalSub(typeNEF, typeRTW, 0)}
				f.units = []domain.Unit{aaoUnit("r1", "83", 1), aaoUnit("r2", "83", 2), aaoUnit("r3", "83", 3)}
			},
			want: []string{
				"RTW 2 assigned 0 missing 0 [r1 r2] subs [] more 0",
				"NEF 1 assigned 0 missing 0 [] subs [r3<NEF/1] more 0",
			},
		},
		{
			name: "max distance for all, units without a position last by call sign",
			setup: func(f *aaoFixture) {
				f.rule.MaxDistanceM = &maxDistance
				f.rule.Items[0].Count = 4
				f.subs = []domain.AaoSubstitution{globalSub(typeNEF, typeKTW, 0)}
				f.units = []domain.Unit{
					aaoUnit("r10", "83", -1), aaoUnit("r9", "83", -1), aaoUnit("r1", "83", 2), aaoUnit("r2", "83", 3),
					aaoUnit("k1", "85", 3), aaoUnit("k2", "85", -1),
				}
			},
			want: []string{
				"RTW 2 assigned 0 missing 0 [r1 r9] subs [] more 1",
				"NEF 4 assigned 0 missing 3 [] subs [k2<NEF/1] more 0",
			},
		},
		{
			name: "only units in the caller's scope",
			setup: func(f *aaoFixture) {
				f.scopes = map[string]string{"r1": "other"}
				f.units = []domain.Unit{aaoUnit("r1", "83", 1), aaoUnit("r2", "83", 2)}
			},
			want: []string{
				"RTW 2 assigned 0 missing 1 [r2] subs [] more 0",
				nefMissing,
			},
		},
		{
			name: "an unrestricted caller sees every scope",
			setup: func(f *aaoFixture) {
				f.scopes = map[string]string{"r1": "other"}
				f.units = []domain.Unit{aaoUnit("r1", "83", 1)}
			},
			// No session: no scope to filter by.
			session: func() context.Context {
				return domain.WithPermissions(context.Background(), domain.NewPermissionSet(domain.PermissionMissionsView))
			},
			want: []string{
				"RTW 2 assigned 0 missing 1 [r1] subs [] more 0",
				nefMissing,
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			f := newAaoFixture()
			tt.setup(f)

			ctx := dispatcher()
			if tt.session != nil {
				ctx = tt.session()
			}

			p, err := f.service().Proposal(ctx, aaoMission)
			if err != nil {
				t.Fatalf("Proposal: %v", err)
			}

			if p.Status != domain.ProposalOK || p.RuleID != aaoRule {
				t.Fatalf("status %q, rule %q; want ok, %q", p.Status, p.RuleID, aaoRule)
			}

			got := make([]string, len(p.Items))
			for i, it := range p.Items {
				got[i] = summary(it)
			}

			if !slices.Equal(got, tt.want) {
				t.Errorf("items\n got %q\nwant %q", got, tt.want)
			}
		})
	}
}

func TestAaoProposalStatus(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		setup func(f *aaoFixture)
		want  domain.ProposalStatus
	}{
		{"open", func(*aaoFixture) {}, domain.ProposalOK},
		{"in progress", func(f *aaoFixture) { f.mission.Status = domain.MissionInProgress }, domain.ProposalOK},
		{"draft", func(f *aaoFixture) { f.mission.Status = domain.MissionDraft }, domain.ProposalNotDispatchable},
		{"done", func(f *aaoFixture) { f.mission.Status = domain.MissionDone }, domain.ProposalNotDispatchable},
		{"no mission type", func(f *aaoFixture) { f.mission.TypeID = "" }, domain.ProposalNoRule},
		{"no rule", func(f *aaoFixture) { f.rule = nil }, domain.ProposalNoRule},
		{"no coordinates", func(f *aaoFixture) { f.mission.Address.Coordinates = nil }, domain.ProposalNoLocation},
		{"invalid coordinates", func(f *aaoFixture) {
			f.mission.Address.Coordinates = &domain.Coordinates{Lat: 91, Lon: 0}
		}, domain.ProposalNoLocation},
		{"no units server", func(f *aaoFixture) { f.noUnits = true }, domain.ProposalUnitsUnavailable},
		{"units server disconnected", func(f *aaoFixture) { f.offline = true }, domain.ProposalUnitsUnavailable},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			f := newAaoFixture()
			tt.setup(f)

			p, err := f.service().Proposal(dispatcher(), aaoMission)
			if err != nil {
				t.Fatalf("Proposal: %v", err)
			}

			if p.Status != tt.want {
				t.Errorf("status = %q, want %q", p.Status, tt.want)
			}

			if p.Status != domain.ProposalOK && len(p.Items) != 0 {
				t.Errorf("items = %v, want none", p.Items)
			}
		})
	}
}

func TestAaoProposalAccess(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		session func() context.Context
		mission string
		want    error
	}{
		{"no missions.view", as(""), aaoMission, domain.ErrForbidden},
		{"mission of another scope", as("other", domain.PermissionMissionsView), aaoMission, domain.ErrNotFound},
		{"unknown mission", dispatcher, "00000000-0000-7000-8000-0000000000ff", domain.ErrNotFound},
		{"invalid ID", dispatcher, "x", domain.ErrNotFound},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			_, err := newAaoFixture().service().Proposal(tt.session(), tt.mission)
			if !errors.Is(err, tt.want) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestAaoCandidates(t *testing.T) {
	t.Parallel()

	f := newAaoFixture()
	f.subs = []domain.AaoSubstitution{globalSub(typeRTW, typeKTW, 0)}
	f.units = []domain.Unit{
		aaoUnit("r1", "83", 1), aaoUnit("r2", "83", 2), aaoUnit("r3", "83", 3), aaoUnit("r4", "83", -1),
		aaoUnit("k1", "85", 1), aaoUnit("k2", "85", 2),
	}
	svc := f.service()

	tests := []struct {
		name          string
		offset, limit int
		want          []string
		more          int
	}{
		{"first page", 0, 3, []string{"r3", "r4", "k1<RTW/1"}, 1},
		{"last page", 3, 3, []string{"k2<RTW/1"}, 0},
		{"past the end", 9, 3, []string{}, 0},
		{"default limit", 0, 0, []string{"r3", "r4", "k1<RTW/1", "k2<RTW/1"}, 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			c, err := svc.Candidates(dispatcher(), aaoMission, aaoItemRTW, tt.offset, tt.limit)
			if err != nil {
				t.Fatalf("Candidates: %v", err)
			}

			got := make([]string, len(c.Units))
			for i, u := range c.Units {
				got[i] = u.Unit.ID
				if u.SubstituteFor != "" {
					got[i] += fmt.Sprintf("<%s/%d", aaoTypes[u.SubstituteFor].Name, u.Level)
				}
			}

			if c.Status != domain.ProposalOK || !slices.Equal(got, tt.want) || c.MoreAvailable != tt.more {
				t.Errorf("got %s %q more %d, want ok %q more %d", c.Status, got, c.MoreAvailable, tt.want, tt.more)
			}
		})
	}

	for _, tc := range []struct {
		name         string
		item         string
		offset, limt int
		want         error
	}{
		{"unknown item", "00000000-0000-7000-8000-0000000000ff", 0, 0, domain.ErrNotFound},
		{"invalid item", "x", 0, 0, usecase.ErrInvalidFilter},
		{"negative offset", aaoItemRTW, -1, 0, usecase.ErrInvalidFilter},
		{"limit too large", aaoItemRTW, 0, 101, usecase.ErrInvalidFilter},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if _, err := svc.Candidates(dispatcher(), aaoMission, tc.item, tc.offset, tc.limt); !errors.Is(err, tc.want) {
				t.Errorf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestAaoAssign(t *testing.T) {
	t.Parallel()

	taken := fmt.Errorf("%w: unit r2 is on another mission", domain.ErrConflict)

	tests := []struct {
		name     string
		setup    func(f *aaoFixture)
		session  func() context.Context
		alarm    bool
		want     []domain.AaoAssignOutcome
		alarmed  []string
		assigned []domain.AaoAssignment
	}{
		{
			name:     "assigns without alarm",
			want:     []domain.AaoAssignOutcome{domain.AaoAssigned, domain.AaoAssigned},
			assigned: []domain.AaoAssignment{{UnitID: "r1"}, {UnitID: "k1", SubstituteFor: typeRTW}},
		},
		{
			name:     "assigns and alarms",
			alarm:    true,
			want:     []domain.AaoAssignOutcome{domain.AaoAssigned, domain.AaoAssigned},
			alarmed:  []string{"r1", "k1"},
			assigned: []domain.AaoAssignment{{UnitID: "r1"}, {UnitID: "k1", SubstituteFor: typeRTW}},
		},
		{
			name:     "without units.alarm assigns only",
			session:  as("", domain.PermissionMissionsView, domain.PermissionMissionsEdit),
			alarm:    true,
			want:     []domain.AaoAssignOutcome{domain.AaoAssignedAlarmNotPermitted, domain.AaoAssignedAlarmNotPermitted},
			assigned: []domain.AaoAssignment{{UnitID: "r1"}, {UnitID: "k1", SubstituteFor: typeRTW}},
		},
		{
			name:     "a failed unit does not stop the others",
			setup:    func(f *aaoFixture) { f.assignErr = map[string]error{"r1": taken} },
			alarm:    true,
			want:     []domain.AaoAssignOutcome{domain.AaoAssignFailed, domain.AaoAssigned},
			alarmed:  []string{"k1"},
			assigned: []domain.AaoAssignment{{UnitID: "k1", SubstituteFor: typeRTW}},
		},
		{
			name:     "alarm failures are reported per unit",
			setup:    func(f *aaoFixture) { f.alarmErr = usecase.ErrUnitsUnavailable },
			alarm:    true,
			want:     []domain.AaoAssignOutcome{domain.AaoAssignedAlarmFailed, domain.AaoAssignedAlarmFailed},
			assigned: []domain.AaoAssignment{{UnitID: "r1"}, {UnitID: "k1", SubstituteFor: typeRTW}},
		},
		{
			name:     "no alarm without coordinates",
			setup:    func(f *aaoFixture) { f.mission.Address.Coordinates = nil },
			alarm:    true,
			want:     []domain.AaoAssignOutcome{domain.AaoAssignedAlarmFailed, domain.AaoAssignedAlarmFailed},
			assigned: []domain.AaoAssignment{{UnitID: "r1"}, {UnitID: "k1", SubstituteFor: typeRTW}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			f := newAaoFixture()
			if tt.setup != nil {
				tt.setup(f)
			}

			ctx := dispatcher()
			if tt.session != nil {
				ctx = tt.session()
			}

			res, err := f.service().Assign(ctx, aaoMission,
				[]domain.AaoAssignment{{UnitID: "r1"}, {UnitID: "k1", SubstituteFor: typeRTW}}, tt.alarm)
			if err != nil {
				t.Fatalf("Assign: %v", err)
			}

			got := make([]domain.AaoAssignOutcome, len(res))
			for i, r := range res {
				got[i] = r.Outcome
				if (r.Outcome == domain.AaoAssigned || r.Outcome == domain.AaoAssignedAlarmNotPermitted) != (r.Err == nil) {
					t.Errorf("%s: outcome %s with error %v", r.UnitID, r.Outcome, r.Err)
				}
			}

			if !slices.Equal(got, tt.want) {
				t.Errorf("outcomes = %q, want %q", got, tt.want)
			}

			if !slices.Equal(f.assigned, tt.assigned) {
				t.Errorf("assigned %v, want %v", f.assigned, tt.assigned)
			}

			alarmed := make([]string, len(f.alarms))
			for i, a := range f.alarms {
				alarmed[i] = a.UnitID
			}

			if !slices.Equal(alarmed, tt.alarmed) {
				t.Errorf("alarmed %q, want %q", alarmed, tt.alarmed)
			}
		})
	}
}

// wantAlarm is the test mission's alarm for the unit, titled title.
func wantAlarm(unitID, title string) domain.UnitNotification {
	return domain.UnitNotification{
		Kind: domain.UnitNotificationAlarm, UnitID: unitID, Coordinates: &domain.Coordinates{Lat: aaoAt.Lat, Lon: aaoAt.Lon}, Title: title,
		Address: "Main St 1, Bonn", Details: "Fall on stairs", ReferenceID: aaoMission,
	}
}

func TestAaoAssignAlarmContent(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		name  string
		setup func(f *aaoFixture)
		title string
	}{
		{"titled by the mission type", func(*aaoFixture) {}, "Medical emergency"},
		{"titled by the event without a type", func(f *aaoFixture) { f.mission.TypeID = "" }, "Fall on stairs"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			f := newAaoFixture()
			tt.setup(f)

			if _, err := f.service().Assign(dispatcher(), aaoMission, []domain.AaoAssignment{{UnitID: "r1"}}, true); err != nil {
				t.Fatalf("Assign: %v", err)
			}

			want := wantAlarm("r1", tt.title)
			if len(f.alarms) != 1 || !reflect.DeepEqual(f.alarms[0], want) {
				t.Errorf("alarms = %+v, want %+v", f.alarms, want)
			}
		})
	}
}

func TestAaoAssignRejects(t *testing.T) {
	t.Parallel()

	many := make([]domain.AaoAssignment, domain.MaxAaoAssignUnits+1)
	for i := range many {
		many[i].UnitID = fmt.Sprint("u", i)
	}

	tests := []struct {
		name    string
		session func() context.Context
		units   []domain.AaoAssignment
		want    error
	}{
		{"no units", dispatcher, nil, domain.ErrInvalid},
		{"too many units", dispatcher, many, domain.ErrInvalid},
		{"a unit twice", dispatcher, []domain.AaoAssignment{{UnitID: "r1"}, {UnitID: "r1"}}, domain.ErrInvalid},
		{"no missions.edit", as("", domain.PermissionMissionsView), []domain.AaoAssignment{{UnitID: "r1"}}, domain.ErrForbidden},
		{
			"mission of another scope", as("other", domain.PermissionMissionsView, domain.PermissionMissionsEdit),
			[]domain.AaoAssignment{{UnitID: "r1"}},
			domain.ErrNotFound,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			f := newAaoFixture()

			if _, err := f.service().Assign(tt.session(), aaoMission, tt.units, true); !errors.Is(err, tt.want) {
				t.Errorf("err = %v, want %v", err, tt.want)
			}

			if len(f.assigned) != 0 {
				t.Errorf("assigned %v, want none", f.assigned)
			}
		})
	}
}

func TestAaoAlarm(t *testing.T) {
	t.Parallel()

	released := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)

	tests := []struct {
		name    string
		setup   func(f *aaoFixture)
		session func() context.Context
		id      string
		want    error
	}{
		{name: "alarms the unit to its mission"},
		{name: "needs units.alarm", session: as("", domain.PermissionMissionsView, domain.PermissionMissionsEdit), want: domain.ErrForbidden},
		{name: "an unknown assignment", id: "00000000-0000-7000-8000-0000000000c2", want: domain.ErrNotFound},
		{name: "not an ID", id: "nope", want: domain.ErrNotFound},
		{name: "mission of another scope", session: as("other", domain.PermissionUnitsAlarm), want: domain.ErrNotFound},
		{name: "a closed mission", setup: func(f *aaoFixture) { f.mission.Status, f.mission.UpdatedAt = domain.MissionClosed, time.Now() }, want: domain.ErrMissionClosed},
		{name: "a released unit", setup: func(f *aaoFixture) { f.onMission[0].ReleasedAt = &released }, want: domain.ErrConflict},
		{name: "no coordinates", setup: func(f *aaoFixture) { f.mission.Address.Coordinates = nil }, want: usecase.ErrNoAlarmLocation},
		{name: "no units server", setup: func(f *aaoFixture) { f.noUnits = true }, want: usecase.ErrUnitsUnavailable},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			f := newAaoFixture()
			f.onMission = []domain.MissionUnit{{ID: aaoAssignment, MissionID: aaoMission, UnitID: "r1"}}

			if tt.setup != nil {
				tt.setup(f)
			}

			ctx := dispatcher()
			if tt.session != nil {
				ctx = tt.session()
			}

			id := cmp.Or(tt.id, aaoAssignment)

			err := f.service().Alarm(ctx, id)
			if !errors.Is(err, tt.want) || (tt.want == nil) != (err == nil) {
				t.Fatalf("Alarm: %v, want %v", err, tt.want)
			}

			if tt.want != nil {
				if len(f.alarms) != 0 {
					t.Errorf("alarms = %+v, want none", f.alarms)
				}

				return
			}

			want := wantAlarm("r1", "Medical emergency")
			if len(f.alarms) != 1 || !reflect.DeepEqual(f.alarms[0], want) {
				t.Errorf("alarms = %+v, want %+v", f.alarms, want)
			}
		})
	}
}

func TestAaoNotify(t *testing.T) {
	t.Parallel()

	released := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	update := domain.MissionNotice{
		Kind: domain.UnitNotificationMissionUpdate,
		Changed: []domain.UnitNotificationField{
			domain.UnitNotificationFieldType, domain.UnitNotificationFieldAddress, domain.UnitNotificationFieldType,
		},
	}
	abort := domain.MissionNotice{Kind: domain.UnitNotificationMissionAbort, Reason: " False alarm "}

	wantUpdate := wantAlarm("r1", "Medical emergency")
	wantUpdate.Kind = domain.UnitNotificationMissionUpdate
	wantUpdate.Changed = []domain.UnitNotificationField{domain.UnitNotificationFieldAddress, domain.UnitNotificationFieldType}

	wantAbort := wantAlarm("r1", "Medical emergency")
	wantAbort.Kind, wantAbort.Details = domain.UnitNotificationMissionAbort, "False alarm"

	noPlace := wantAbort
	noPlace.Coordinates = nil

	tests := []struct {
		name    string
		notice  domain.MissionNotice
		setup   func(f *aaoFixture)
		session func() context.Context
		want    domain.UnitNotification
		wantErr error
	}{
		{name: "an update carries the mission as it is", notice: update, want: wantUpdate},
		{name: "an abort carries its reason", notice: abort, want: wantAbort},
		{name: "needs no coordinates", notice: abort, setup: func(f *aaoFixture) { f.mission.Address.Coordinates = nil }, want: noPlace},
		{name: "an update of nothing", notice: domain.MissionNotice{Kind: domain.UnitNotificationMissionUpdate}, wantErr: domain.ErrInvalid},
		{name: "an alarm", notice: domain.MissionNotice{Kind: domain.UnitNotificationAlarm}, wantErr: domain.ErrInvalid},
		{name: "an update with a reason", notice: domain.MissionNotice{Kind: update.Kind, Changed: update.Changed, Reason: "x"}, wantErr: domain.ErrInvalid},
		{name: "needs units.alarm", notice: abort, session: as("", domain.PermissionMissionsView, domain.PermissionMissionsEdit), wantErr: domain.ErrForbidden},
		{name: "a mission out of scope", notice: abort, session: as("other", domain.PermissionUnitsAlarm), wantErr: domain.ErrNotFound},
		{
			name: "a closed mission", notice: abort, wantErr: domain.ErrMissionClosed,
			setup: func(f *aaoFixture) { f.mission.Status, f.mission.UpdatedAt = domain.MissionClosed, time.Now() },
		},
		{name: "a released unit", notice: abort, setup: func(f *aaoFixture) { f.onMission[0].ReleasedAt = &released }, wantErr: domain.ErrConflict},
		{name: "no units server", notice: abort, setup: func(f *aaoFixture) { f.noUnits = true }, wantErr: usecase.ErrUnitsUnavailable},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			f := newAaoFixture()
			f.onMission = []domain.MissionUnit{{ID: aaoAssignment, MissionID: aaoMission, UnitID: "r1"}}

			if tt.setup != nil {
				tt.setup(f)
			}

			ctx := dispatcher()
			if tt.session != nil {
				ctx = tt.session()
			}

			err := f.service().Notify(ctx, aaoAssignment, tt.notice)
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) || len(f.alarms) != 0 {
					t.Fatalf("Notify: %v, sent %+v; want %v and nothing sent", err, f.alarms, tt.wantErr)
				}

				return
			}

			if err != nil || len(f.alarms) != 1 || !reflect.DeepEqual(f.alarms[0], tt.want) {
				t.Errorf("Notify: %v, sent %+v; want %+v", err, f.alarms, tt.want)
			}
		})
	}
}
