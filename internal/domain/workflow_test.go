package domain_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"nilswitt.dev/tmd-api/internal/domain"
)

var workflowNow = time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)

const (
	missionA = "0190a000-0000-7000-8000-000000000001"
	missionB = "0190a000-0000-7000-8000-000000000002"
)

// node returns the graph node id of kind with params.
func node(t *testing.T, id, kind string, params any) domain.WorkflowGraphNode {
	t.Helper()

	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}

	return domain.WorkflowGraphNode{ID: id, Kind: kind, Params: raw}
}

func edge(from, port, to string) domain.WorkflowEdge {
	return domain.WorkflowEdge{From: from, Port: port, To: to}
}

// compile returns the compiled workflow named name with graph g.
func compile(t *testing.T, g domain.WorkflowGraph) *domain.Workflow {
	t.Helper()

	w := &domain.Workflow{Name: "test", Enabled: true, Graph: g}
	if err := domain.CompileWorkflow(w); err != nil {
		t.Fatalf("CompileWorkflow: %v", err)
	}

	return w
}

// startGraph is "Start an open mission when it is done": a mission set to
// done that is tagged "auto" is reopened as in progress.
func startGraph(t *testing.T) domain.WorkflowGraph {
	t.Helper()

	return domain.WorkflowGraph{
		Nodes: []domain.WorkflowGraphNode{
			node(t, "trigger", domain.TriggerMissionStatusChanged, &domain.MissionStatusChangedTrigger{
				ToStatuses: []domain.MissionStatus{domain.MissionDone, domain.MissionDone},
			}),
			node(t, "is-done", domain.FilterMissionStatus, &domain.MissionStatusFilter{Statuses: []domain.MissionStatus{domain.MissionDone}}),
			node(t, "start", domain.ActionSetMissionStatus, &domain.SetMissionStatusAction{Status: domain.MissionInProgress}),
		},
		Edges: []domain.WorkflowEdge{edge("trigger", "next", "is-done"), edge("is-done", "true", "start")},
	}
}

func TestCompileWorkflow(t *testing.T) {
	t.Parallel()
	w := compile(t, startGraph(t))

	trigger, ok := w.Trigger().(*domain.MissionStatusChangedTrigger)
	if !ok || !slices.Equal(trigger.ToStatuses, []domain.MissionStatus{domain.MissionDone}) {
		t.Errorf("trigger = %+v", w.Trigger())
	}
	// The parameters are stored in their canonical form, defaults included.
	if params := string(w.Graph.Nodes[1].Params); !strings.Contains(params, `"mission":{"ref":"trigger.mission"}`) {
		t.Errorf("filter params = %s, want the default mission", params)
	}
}

func TestCompileWorkflow_Invalid(t *testing.T) {
	t.Parallel()

	for name, change := range map[string]func(*domain.WorkflowGraph){
		"no trigger": func(g *domain.WorkflowGraph) { g.Nodes = g.Nodes[1:]; g.Edges = g.Edges[1:] },
		"two triggers": func(g *domain.WorkflowGraph) {
			g.Nodes = append(g.Nodes, domain.WorkflowGraphNode{ID: "again", Kind: domain.TriggerMissionCreated})
		},
		"bad status":    func(g *domain.WorkflowGraph) { g.Nodes[0].Params = json.RawMessage(`{"to_statuses":["x"]}`) },
		"unknown param": func(g *domain.WorkflowGraph) { g.Nodes[0].Params = json.RawMessage(`{"statuses":["open"]}`) },
		"unknown kind":  func(g *domain.WorkflowGraph) { g.Nodes[2].Kind = "x" },
		"to draft":      func(g *domain.WorkflowGraph) { g.Nodes[2].Params = json.RawMessage(`{"status":"draft"}`) },
		"empty filter":  func(g *domain.WorkflowGraph) { g.Nodes[1].Params = json.RawMessage(`{"statuses":[]}`) },
		"bad ref":       func(g *domain.WorkflowGraph) { g.Nodes[2].Params = json.RawMessage(`{"mission":{"ref":"a..b"}}`) },
		"not seeded": func(g *domain.WorkflowGraph) {
			g.Nodes[2].Params = json.RawMessage(`{"mission":{"ref":"trigger.nope"}}`)
		},
		"duplicate id":   func(g *domain.WorkflowGraph) { g.Nodes[2].ID = "is-done" },
		"bad id":         func(g *domain.WorkflowGraph) { g.Nodes[2].ID = "a.b" },
		"bad port":       func(g *domain.WorkflowGraph) { g.Edges[1].Port = "next" },
		"unknown target": func(g *domain.WorkflowGraph) { g.Edges[1].To = "x" },
		"to the trigger": func(g *domain.WorkflowGraph) { g.Edges = append(g.Edges, edge("start", "next", "trigger")) },
		"not seeded in a template": func(g *domain.WorkflowGraph) {
			g.Nodes = append(g.Nodes, domain.WorkflowGraphNode{
				ID: "log", Kind: domain.ActionAddLogEntry, Params: json.RawMessage(`{"text":"{{trigger.task.id}}"}`),
			})
		},
		"bad log type": func(g *domain.WorkflowGraph) {
			g.Nodes = append(g.Nodes, domain.WorkflowGraphNode{
				ID: "log", Kind: domain.ActionAddLogEntry, Params: json.RawMessage(`{"text":"x","type":"note"}`),
			})
		},
		"two edges on a port": func(g *domain.WorkflowGraph) { g.Edges = append(g.Edges, edge("is-done", "true", "is-done")) },
		"cycle":               func(g *domain.WorkflowGraph) { g.Edges = append(g.Edges, edge("start", "next", "is-done")) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			g := startGraph(t)
			change(&g)

			err := domain.CompileWorkflow(&domain.Workflow{Graph: g})
			if !errors.Is(err, domain.ErrInvalidWorkflow) || !errors.Is(err, domain.ErrInvalid) {
				t.Errorf("CompileWorkflow() error = %v, want ErrInvalidWorkflow", err)
			}
		})
	}
}

func TestCompileWorkflow_Drafts(t *testing.T) {
	t.Parallel()
	// A node the trigger does not lead to is kept, but never runs.
	g := startGraph(t)
	g.Edges = g.Edges[:1]

	w := compile(t, g)
	if len(w.Graph.Nodes) != 3 {
		t.Errorf("nodes = %d, want 3", len(w.Graph.Nodes))
	}
}

func TestWorkflow_Matches(t *testing.T) {
	t.Parallel()
	w := compile(t, startGraph(t))

	m := domain.Mission{ID: missionA, Status: domain.MissionDone}
	for name, tc := range map[string]struct {
		ev   domain.WorkflowEvent
		want bool
	}{
		"to done":        {domain.MissionStatusEvent(m, domain.MissionOpen, domain.MissionDone), true},
		"to open":        {domain.MissionStatusEvent(m, domain.MissionDraft, domain.MissionOpen), false},
		"unchanged":      {domain.MissionStatusEvent(m, domain.MissionDone, domain.MissionDone), false},
		"another kind":   {domain.MissionCreatedEvent(m), false},
		"without status": {domain.WorkflowEvent{Kind: domain.TriggerMissionStatusChanged}, false},
	} {
		if got := w.Matches(tc.ev); got != tc.want {
			t.Errorf("%s: Matches() = %t, want %t", name, got, tc.want)
		}
	}

	w.Enabled = false
	if w.Matches(domain.MissionStatusEvent(m, domain.MissionOpen, domain.MissionDone)) {
		t.Error("a disabled workflow matches")
	}

	if (&domain.Workflow{Enabled: true}).Matches(domain.MissionCreatedEvent(m)) {
		t.Error("a workflow that is not compiled matches")
	}
}

var errFake = errors.New("fake")

// fakeEffects keeps missions in memory and records the log entries, tasks
// and the units released.
type fakeEffects struct {
	missions map[string]*domain.Mission
	logs     []string
	tasks    []domain.Task
	released []string
	alarms   []domain.UnitNotification
	// fail, if set, fails every mission change.
	fail error
}

func newFakeEffects(ms ...*domain.Mission) *fakeEffects {
	f := &fakeEffects{missions: map[string]*domain.Mission{}}
	for _, m := range ms {
		f.missions[m.ID] = m
	}

	return f
}

func (f *fakeEffects) Mission(_ context.Context, id string) (domain.Mission, error) {
	m, ok := f.missions[id]
	if !ok {
		return domain.Mission{}, domain.ErrNotFound
	}

	return *m, nil
}

func (f *fakeEffects) UpdateMission(_ context.Context, id string, p domain.WorkflowMissionPatch) (domain.Mission, error) {
	if f.fail != nil {
		return domain.Mission{}, f.fail
	}

	m, ok := f.missions[id]
	if !ok {
		return domain.Mission{}, domain.ErrNotFound
	}

	if p.Status != nil {
		m.Status = *p.Status
	}

	if p.OccurredEvent != nil {
		m.OccurredEvent = *p.OccurredEvent
	}

	m.Tags = domain.ApplyTagChanges(m.Tags, p.TagsAdd, p.TagsRemove)

	return *m, nil
}

func (f *fakeEffects) AddLogEntry(_ context.Context, missionID, typeID, text string) (domain.LogEntry, error) {
	f.logs = append(f.logs, typeID+": "+text)
	return domain.LogEntry{ID: "entry", MissionID: missionID, TypeID: typeID, Text: text}, nil
}

func (f *fakeEffects) CreateTask(_ context.Context, wt domain.WorkflowTask) (domain.Task, error) {
	t := domain.Task{
		ID: fmt.Sprintf("task-%d", len(f.tasks)), MissionID: wt.MissionID, Name: wt.Name, Description: wt.Description,
		ScheduledAt: wt.ScheduledAt, Action: wt.Action,
	}
	f.tasks = append(f.tasks, t)

	return t, nil
}

func (f *fakeEffects) ReleaseUnit(_ context.Context, unitID string) (domain.MissionUnit, error) {
	if unitID != "u1" {
		return domain.MissionUnit{}, fmt.Errorf("unit %q: %w", unitID, domain.ErrNotFound)
	}

	f.released = append(f.released, unitID)
	at := workflowNow

	return domain.MissionUnit{ID: "assignment-1", MissionID: missionA, UnitID: unitID, ReleasedAt: &at, ReleasedBy: "workflow:test"}, nil
}

func (f *fakeEffects) SendUnitNotification(_ context.Context, a domain.UnitNotification) (domain.UnitNotification, error) {
	f.alarms = append(f.alarms, a)
	a.ID = "alarm-1"

	return a, nil
}

func (f *fakeEffects) MissionPatients(_ context.Context, missionID string) ([]domain.Patient, error) {
	return []domain.Patient{{ID: "patient-1", Missions: []domain.PatientMission{{MissionID: missionID}}}}, nil
}

func (f *fakeEffects) LinkPatient(_ context.Context, patientID, missionID string) (domain.Patient, error) {
	return domain.Patient{ID: patientID, Missions: []domain.PatientMission{{MissionID: missionID}}}, nil
}

func TestUnitWorkflows(t *testing.T) {
	t.Parallel()

	statusGraph := func(params *domain.UnitStatusChangedTrigger) *domain.Workflow {
		return compile(t, domain.WorkflowGraph{
			Nodes: []domain.WorkflowGraphNode{
				node(t, "trigger", domain.TriggerUnitStatusChanged, params),
				node(t, "release", domain.ActionReleaseUnit, map[string]any{}),
			},
			Edges: []domain.WorkflowEdge{edge("trigger", "next", "release")},
		})
	}
	three, four := 3, 4
	mission := domain.Mission{ID: missionA, OccurredEvent: eventFire, Status: domain.MissionInProgress}
	assignment := domain.MissionUnit{ID: "assignment-1", MissionID: missionA, UnitID: "u1", UnitName: unitRTW1}
	unit := &domain.Unit{ID: "u1", Name: unitRTW1, CallSign: "RK 1", Status: &domain.UnitStatus{Code: 4}}
	change := domain.UnitStatusChange{UnitID: "u1", From: &three, To: &four, At: workflowNow}
	onMission := domain.UnitStatusEvent(change, unit, &assignment, &mission)
	nowhere := domain.UnitStatusEvent(change, unit, nil, nil)
	unknownFrom := domain.UnitStatusEvent(domain.UnitStatusChange{UnitID: "u1", To: &four, At: workflowNow}, nil, nil, nil)

	for name, tc := range map[string]struct {
		params *domain.UnitStatusChangedTrigger
		ev     domain.WorkflowEvent
		want   bool
	}{
		"any":                     {&domain.UnitStatusChangedTrigger{}, nowhere, true},
		"to 4":                    {&domain.UnitStatusChangedTrigger{ToStatuses: []int{4, 4}}, nowhere, true},
		"to 3":                    {&domain.UnitStatusChangedTrigger{ToStatuses: []int{3}}, nowhere, false},
		"from 3":                  {&domain.UnitStatusChangedTrigger{FromStatuses: []int{3}}, nowhere, true},
		"from 3, unknown":         {&domain.UnitStatusChangedTrigger{FromStatuses: []int{3}}, unknownFrom, false},
		"assigned only, nowhere":  {&domain.UnitStatusChangedTrigger{AssignedOnly: true}, nowhere, false},
		"assigned only, assigned": {&domain.UnitStatusChangedTrigger{AssignedOnly: true}, onMission, true},
		"other kind":              {&domain.UnitStatusChangedTrigger{}, domain.MissionCreatedEvent(mission), false},
	} {
		if got := statusGraph(tc.params).Matches(tc.ev); got != tc.want {
			t.Errorf("%s: Matches = %v, want %v", name, got, tc.want)
		}
	}

	fx := newFakeEffects()

	run := statusGraph(&domain.UnitStatusChangedTrigger{}).Run(t.Context(), onMission, fx, workflowNow)
	if run.Err != nil || !slices.Equal(fx.released, []string{"u1"}) {
		t.Fatalf("run %+v, released %v", run, fx.released)
	}

	for path, want := range map[string]any{
		"trigger.unit.call_sign": "RK 1", "trigger.unit.status": 4.0, "trigger.from": 3.0, "trigger.to": 4.0,
		"trigger.mission.occurred_event": eventFire, "trigger.assignment.unit_name": unitRTW1,
		"steps.release.released": true, "steps.release.unit_id": "u1",
	} {
		if got, _ := run.Context.Get(path); got != want {
			t.Errorf("%s = %v, want %v", path, got, want)
		}
	}
	// Without a mission, the context has none; the unit is known by the change.
	run = statusGraph(&domain.UnitStatusChangedTrigger{}).Run(t.Context(), unknownFrom, newFakeEffects(), workflowNow)
	if _, ok := run.Context.Get("trigger.mission"); ok {
		t.Error("trigger.mission set for a unit on no mission")
	}

	if got, _ := run.Context.Get("trigger.from"); got != nil {
		t.Errorf("trigger.from = %v, want null", got)
	}

	// The assignment triggers; the unit falls back to the assignment's.
	assigned := compile(t, domain.WorkflowGraph{Nodes: []domain.WorkflowGraphNode{
		node(t, "trigger", domain.TriggerUnitAssigned, nil),
	}})

	ev := domain.UnitAssignmentEvent(domain.TriggerUnitAssigned, assignment, nil, mission)
	if !assigned.Matches(ev) || assigned.Matches(domain.UnitAssignmentEvent(domain.TriggerLastUnitReleased, assignment, nil, mission)) {
		t.Error("unit_assigned matches the wrong events")
	}

	if got, _ := assigned.Run(t.Context(), ev, newFakeEffects(), workflowNow).Context.Get("trigger.unit.name"); got != unitRTW1 {
		t.Errorf("trigger.unit.name = %v", got)
	}

	// A fixed unit replaces the default ref.
	fixed := compile(t, domain.WorkflowGraph{
		Nodes: []domain.WorkflowGraphNode{
			node(t, "trigger", domain.TriggerUnitStatusChanged, nil),
			node(t, "release", domain.ActionReleaseUnit, map[string]any{"unit": map[string]any{"value": "u2"}}),
		},
		Edges: []domain.WorkflowEdge{edge("trigger", "next", "release")},
	})
	if run := fixed.Run(t.Context(), onMission, newFakeEffects(), workflowNow); run.Err == nil ||
		!strings.Contains(run.Err.Error(), `"u2"`) {
		t.Errorf("fixed unit: %v, want u2 released", run.Err)
	}

	// A mission trigger has no unit to release by default.
	err := domain.CompileWorkflow(&domain.Workflow{Name: "x", Graph: domain.WorkflowGraph{
		Nodes: []domain.WorkflowGraphNode{
			node(t, "trigger", domain.TriggerMissionCreated, nil),
			node(t, "release", domain.ActionReleaseUnit, nil),
		},
		Edges: []domain.WorkflowEdge{edge("trigger", "next", "release")},
	}})
	if !errors.Is(err, domain.ErrInvalidWorkflow) {
		t.Errorf("release_unit after mission_created: %v", err)
	}

	if err := domain.CompileWorkflow(&domain.Workflow{Name: "x", Graph: domain.WorkflowGraph{Nodes: []domain.WorkflowGraphNode{
		node(t, "trigger", domain.TriggerUnitStatusChanged, map[string]any{"to_statuses": []int{10}}),
	}}}); !errors.Is(err, domain.ErrInvalidWorkflow) {
		t.Errorf("FMS status 10: %v", err)
	}
}

// branchingWorkflow, on a mission created: if it has the tag BMA, logs
// a line and remembers its event; else sets it open. Either way, it tags
// it "seen-<status>".
func branchingWorkflow(t *testing.T) *domain.Workflow {
	t.Helper()

	return compile(t, domain.WorkflowGraph{
		Nodes: []domain.WorkflowGraphNode{
			node(t, "trigger", domain.TriggerMissionCreated, nil),
			node(t, "bma", domain.FilterMissionHasTag, &domain.MissionHasTagFilter{Tag: "bma"}),
			node(t, "log", domain.ActionAddLogEntry, &domain.AddLogEntryAction{
				Text: "Alarm at {{trigger.mission.address.object_name}}: {{trigger.mission.occurred_event}}", Output: "entry",
			}),
			node(t, "remember", domain.ActionSetVariable, &domain.SetVariableAction{Name: "event", Value: domain.RefValue("trigger.mission.occurred_event")}),
			node(t, statusOpen, domain.ActionSetMissionStatus, &domain.SetMissionStatusAction{Status: domain.MissionOpen}),
			node(t, "seen", domain.ActionAddMissionTag, &domain.MissionTagAction{Tag: "seen-{{trigger.mission.status}}"}),
		},
		Edges: []domain.WorkflowEdge{
			edge("trigger", "next", "bma"), edge("bma", "true", "log"), edge("log", "next", "remember"),
			edge("remember", "next", "seen"), edge("bma", "false", statusOpen), edge(statusOpen, "next", "seen"),
		},
	})
}

func steps(run domain.WorkflowRun) string {
	out := make([]string, len(run.Steps))
	for i, s := range run.Steps {
		out[i] = s.Node + ":" + s.Port
	}

	return strings.Join(out, " ")
}

func TestWorkflow_Run(t *testing.T) {
	t.Parallel()
	w := branchingWorkflow(t)

	t.Run("true", func(t *testing.T) {
		t.Parallel()

		m := &domain.Mission{
			ID: missionA, OccurredEvent: eventFire, Status: domain.MissionDraft, Tags: []string{"BMA"},
			Address: domain.Address{ObjectName: "School"},
		}
		fx := newFakeEffects(m)

		run := w.Run(t.Context(), domain.MissionCreatedEvent(*m), fx, workflowNow)
		if run.Err != nil {
			t.Fatal(run.Err)
		}

		if got, want := steps(run), "trigger:next bma:true log:next remember:next seen:next"; got != want {
			t.Errorf("steps = %s, want %s", got, want)
		}

		if want := []string{": Alarm at School: Fire"}; !slices.Equal(fx.logs, want) {
			t.Errorf("logs = %q, want %q", fx.logs, want)
		}

		for path, want := range map[string]any{
			"vars.event": eventFire, "vars.entry.text": "Alarm at School: Fire", "steps.seen.tags.1": "seen-draft",
		} {
			if got, _ := run.Context.Get(path); got != want {
				t.Errorf("%s = %v, want %v", path, got, want)
			}
		}

		if m.Status != domain.MissionDraft {
			t.Errorf("the false branch ran: mission %s", m.Status)
		}
	})

	t.Run("false", func(t *testing.T) {
		t.Parallel()

		m := &domain.Mission{ID: missionA, Status: domain.MissionDraft}
		fx := newFakeEffects(m)

		run := w.Run(t.Context(), domain.MissionCreatedEvent(*m), fx, workflowNow)
		if got, want := steps(run), "trigger:next bma:false open:next seen:next"; run.Err != nil || got != want {
			t.Errorf("steps = %s, %v; want %s", got, run.Err, want)
		}

		if m.Status != domain.MissionOpen || len(fx.logs) > 0 {
			t.Errorf("mission %s, logs %q", m.Status, fx.logs)
		}
	})
}

func TestWorkflow_RunErrorPort(t *testing.T) {
	t.Parallel()
	g := domain.WorkflowGraph{
		Nodes: []domain.WorkflowGraphNode{
			node(t, "trigger", domain.TriggerMissionCreated, nil),
			node(t, "start", domain.ActionSetMissionStatus, &domain.SetMissionStatusAction{Status: domain.MissionOpen}),
			node(t, "log", domain.ActionAddLogEntry, &domain.AddLogEntryAction{Text: "failed: {{steps.start.error}}"}),
		},
		Edges: []domain.WorkflowEdge{edge("trigger", "next", "start"), edge("start", "error", "log")},
	}
	m := &domain.Mission{ID: missionA, Status: domain.MissionDraft}
	fx := newFakeEffects(m)
	fx.fail = errFake

	run := compile(t, g).Run(t.Context(), domain.MissionCreatedEvent(*m), fx, workflowNow)
	if run.Err != nil || len(run.Steps) != 3 || !errors.Is(run.Steps[1].Err, errFake) {
		t.Fatalf("Run() = %+v", run)
	}

	if want := []string{": failed: fake"}; !slices.Equal(fx.logs, want) {
		t.Errorf("logs = %q, want %q", fx.logs, want)
	}

	// Without an edge from "error", the failure stops the run.
	g.Edges = g.Edges[:1]
	if run := compile(t, g).Run(t.Context(), domain.MissionCreatedEvent(*m), fx, workflowNow); !errors.Is(run.Err, errFake) {
		t.Errorf("Run() error = %v, want the action's", run.Err)
	}
}

func TestWorkflow_RunLoadAndTask(t *testing.T) {
	t.Parallel()

	other := &domain.Mission{ID: missionB, Status: domain.MissionOpen}
	offset := 10
	w := compile(t, domain.WorkflowGraph{
		Nodes: []domain.WorkflowGraphNode{
			node(t, "trigger", domain.TriggerTaskDone, nil),
			node(t, "load", domain.ActionLoadMission, json.RawMessage(`{"id":{"value":"`+other.ID+`"},"output_var":"loaded"}`)),
			node(t, "done", domain.ActionSetMissionStatus, &domain.SetMissionStatusAction{Mission: domain.RefValue("vars.loaded"), Status: domain.MissionDone}),
			node(t, "follow-up", domain.ActionCreateTask, &domain.CreateTaskAction{
				Mission: domain.RefValue("vars.loaded"), Name: "After {{trigger.task.name}}", OffsetMinutes: &offset,
			}),
		},
		Edges: []domain.WorkflowEdge{edge("trigger", "next", "load"), edge("load", "next", "done"), edge("done", "next", "follow-up")},
	})
	m := domain.Mission{ID: missionA, Status: domain.MissionOpen}
	fx := newFakeEffects(other)
	task := domain.Task{ID: "t1", MissionID: m.ID, Name: "Call back"}

	run := w.Run(t.Context(), domain.TaskEvent(domain.TriggerTaskDone, task, m), fx, workflowNow)
	if run.Err != nil || other.Status != domain.MissionDone {
		t.Fatalf("Run() = %+v; other mission %s", run, other.Status)
	}

	if len(fx.tasks) != 1 || fx.tasks[0].Name != "After Call back" || fx.tasks[0].MissionID != other.ID ||
		!fx.tasks[0].ScheduledAt.Equal(workflowNow.Add(10*time.Minute)) {
		t.Errorf("tasks = %+v", fx.tasks)
	}
}

func TestWorkflowNodeTypes(t *testing.T) {
	t.Parallel()

	categories := map[domain.WorkflowNodeCategory]int{}
	for _, nt := range domain.WorkflowNodeTypes() {
		categories[nt.Category]++
		// Every kind decodes with its defaults alone, or says what is
		// missing.
		n, err := domain.DecodeWorkflowNode(nt.Kind, nil)
		if err == nil && n.Kind() != nt.Kind {
			t.Errorf("%s: decoded kind %s", nt.Kind, n.Kind())
		}

		if nt.Label == "" || len(nt.Ports) == 0 {
			t.Errorf("%s: no label or ports: %+v", nt.Kind, nt)
		}

		if nt.Params == nil {
			t.Errorf("%s: params nil, encodes as null", nt.Kind)
		}
	}

	if categories[domain.WorkflowCategoryTrigger] != 12 || categories[domain.WorkflowCategoryFilter] != 3 ||
		categories[domain.WorkflowCategoryAction] != 13 {
		t.Errorf("categories = %v", categories)
	}
}

func TestSendUnitAlarm(t *testing.T) {
	t.Parallel()

	graph := func(params map[string]any) *domain.Workflow {
		return compile(t, domain.WorkflowGraph{
			Nodes: []domain.WorkflowGraphNode{
				node(t, "trigger", domain.TriggerUnitAssigned, nil),
				node(t, "alarm", domain.ActionSendUnitAlarm, params),
			},
			Edges: []domain.WorkflowEdge{edge("trigger", "next", "alarm")},
		})
	}
	mission := &domain.Mission{
		ID: missionA, OccurredEvent: eventFire, Status: domain.MissionInProgress,
		Address: domain.Address{Street: "Main St", HouseNumber: "1", City: "Bonn", Coordinates: &domain.Coordinates{Lat: 50.7, Lon: 7.1}},
	}
	assignment := domain.MissionUnit{ID: "assignment-1", MissionID: missionA, UnitID: "u1", UnitName: unitRTW1}
	ev := domain.UnitAssignmentEvent(domain.TriggerUnitAssigned, assignment, nil, *mission)

	// The defaults: the trigger's unit and mission, the mission's address.
	fx := newFakeEffects(mission)

	run := graph(nil).Run(t.Context(), ev, fx, workflowNow)
	if run.Err != nil || len(fx.alarms) != 1 {
		t.Fatalf("run %+v, alarms %+v", run, fx.alarms)
	}

	want := domain.UnitNotification{
		Kind: domain.UnitNotificationAlarm, UnitID: "u1", Coordinates: &domain.Coordinates{Lat: 50.7, Lon: 7.1}, Title: eventFire, Address: "Main St 1, Bonn", ReferenceID: missionA,
		At: workflowNow.UTC(),
	}
	if got := fx.alarms[0]; !reflect.DeepEqual(got, want) {
		t.Errorf("alarm = %+v, want %+v", got, want)
	}

	for path, want := range map[string]any{"steps.alarm.id": "alarm-1", "steps.alarm.reference_id": missionA} {
		if got, _ := run.Context.Get(path); got != want {
			t.Errorf("%s = %v, want %v", path, got, want)
		}
	}

	// Templates given replace the defaults.
	fx = newFakeEffects(mission)

	run = graph(map[string]any{
		"title": "Alarm: {{trigger.mission.occurred_event}}", "address": "Gate 2", "details": "Unit {{trigger.unit.name}}",
	}).Run(t.Context(), ev, fx, workflowNow)
	if run.Err != nil || len(fx.alarms) != 1 {
		t.Fatalf("run %+v, alarms %+v", run, fx.alarms)
	}

	if a := fx.alarms[0]; a.Title != "Alarm: Fire" || a.Address != "Gate 2" || a.Details != "Unit RTW 1" {
		t.Errorf("alarm = %+v", a)
	}

	// A mission without coordinates cannot be alarmed to.
	noCoords := *mission
	noCoords.Address.Coordinates = nil

	fx = newFakeEffects(&noCoords)
	if run := graph(nil).Run(t.Context(), ev, fx, workflowNow); !errors.Is(run.Err, domain.ErrWorkflowValue) || len(fx.alarms) != 0 {
		t.Errorf("no coordinates: %v, alarms %+v", run.Err, fx.alarms)
	}

	// A title is required.
	err := domain.CompileWorkflow(&domain.Workflow{Name: "x", Graph: domain.WorkflowGraph{
		Nodes: []domain.WorkflowGraphNode{
			node(t, "trigger", domain.TriggerUnitAssigned, nil),
			node(t, "alarm", domain.ActionSendUnitAlarm, map[string]any{"title": " "}),
		},
		Edges: []domain.WorkflowEdge{edge("trigger", "next", "alarm")},
	}})
	if !errors.Is(err, domain.ErrInvalidWorkflow) {
		t.Errorf("blank title: %v", err)
	}
}

func TestSendUnitNotification(t *testing.T) {
	t.Parallel()

	graph := func(params map[string]any) *domain.Workflow {
		return &domain.Workflow{Name: "x", Graph: domain.WorkflowGraph{
			Nodes: []domain.WorkflowGraphNode{
				node(t, "trigger", domain.TriggerUnitAssigned, nil),
				node(t, "notify", domain.ActionSendUnitNotification, params),
			},
			Edges: []domain.WorkflowEdge{edge("trigger", "next", "notify")},
		}}
	}
	// No coordinates: neither an update nor an abort needs them.
	mission := &domain.Mission{
		ID: missionA, OccurredEvent: eventFire, Status: domain.MissionInProgress, Address: domain.Address{Street: "Side St"},
	}
	assignment := domain.MissionUnit{MissionID: missionA, UnitID: "u1", UnitName: unitRTW1}
	ev := domain.UnitAssignmentEvent(domain.TriggerUnitAssigned, assignment, nil, *mission)

	for _, tt := range []struct {
		name    string
		params  map[string]any
		changed []domain.UnitNotificationField
		kind    domain.UnitNotificationKind
		details string
	}{
		{
			name: "update", params: map[string]any{"changed": []string{"position", "address"}}, kind: domain.UnitNotificationMissionUpdate,
			changed: []domain.UnitNotificationField{domain.UnitNotificationFieldAddress, domain.UnitNotificationFieldPosition},
		},
		{
			name: "abort ignores what changed", kind: domain.UnitNotificationMissionAbort, details: "Not needed: RTW 1",
			params: map[string]any{"kind": "mission_abort", "changed": []string{"address"}, "details": "Not needed: {{trigger.unit.name}}"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			wf := graph(tt.params)
			if err := domain.CompileWorkflow(wf); err != nil {
				t.Fatal(err)
			}

			fx := newFakeEffects(mission)

			run := wf.Run(t.Context(), ev, fx, workflowNow)
			if run.Err != nil || len(fx.alarms) != 1 {
				t.Fatalf("run %+v, sent %+v", run, fx.alarms)
			}

			want := domain.UnitNotification{
				Kind: tt.kind, UnitID: "u1", Title: eventFire, Address: mission.Address.Text(), Details: tt.details,
				ReferenceID: missionA, Changed: tt.changed, At: workflowNow.UTC(),
			}
			if got := fx.alarms[0]; !reflect.DeepEqual(got, want) {
				t.Errorf("sent %+v, want %+v", got, want)
			}

			if got, _ := run.Context.Get("steps.notify.kind"); got != string(tt.kind) {
				t.Errorf("steps.notify.kind = %v, want %s", got, tt.kind)
			}
		})
	}

	for name, params := range map[string]map[string]any{
		"an update of nothing": nil,
		"an unknown field":     {"changed": []string{"callee"}},
		"an alarm":             {"kind": "alarm"},
	} {
		if err := domain.CompileWorkflow(graph(params)); !errors.Is(err, domain.ErrInvalidWorkflow) {
			t.Errorf("%s: %v, want ErrInvalidWorkflow", name, err)
		}
	}
}
