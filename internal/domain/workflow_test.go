package domain_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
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

// fakeEffects keeps missions in memory and records the log entries and
// tasks.
type fakeEffects struct {
	missions map[string]*domain.Mission
	logs     []string
	tasks    []domain.Task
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

func (f *fakeEffects) CreateTask(_ context.Context, missionID, name, description string, at *time.Time) (domain.Task, error) {
	t := domain.Task{ID: fmt.Sprintf("task-%d", len(f.tasks)), MissionID: missionID, Name: name, Description: description, ScheduledAt: at}
	f.tasks = append(f.tasks, t)
	return t, nil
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
			node(t, "open", domain.ActionSetMissionStatus, &domain.SetMissionStatusAction{Status: domain.MissionOpen}),
			node(t, "seen", domain.ActionAddMissionTag, &domain.MissionTagAction{Tag: "seen-{{trigger.mission.status}}"}),
		},
		Edges: []domain.WorkflowEdge{
			edge("trigger", "next", "bma"), edge("bma", "true", "log"), edge("log", "next", "remember"),
			edge("remember", "next", "seen"), edge("bma", "false", "open"), edge("open", "next", "seen"),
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
			ID: missionA, OccurredEvent: "Fire", Status: domain.MissionDraft, Tags: []string{"BMA"},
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
			"vars.event": "Fire", "vars.entry.text": "Alarm at School: Fire", "steps.seen.tags.1": "seen-draft",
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
	if categories[domain.WorkflowCategoryTrigger] != 6 || categories[domain.WorkflowCategoryFilter] != 3 ||
		categories[domain.WorkflowCategoryAction] != 8 {
		t.Errorf("categories = %v", categories)
	}
}
