package domain_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

func testContext(t *testing.T) *domain.WorkflowContext {
	t.Helper()

	m := domain.Mission{ID: missionA, OccurredEvent: eventFire, Status: domain.MissionOpen, Tags: []string{"a", "b"}}

	return domain.NewWorkflowContext(nil, map[string]any{
		"mission": domain.MissionContext(m), "to": 3, "callsign": "RTW", "blank": "",
	})
}

func TestWorkflowContext_GetSet(t *testing.T) {
	t.Parallel()

	wc := testContext(t)

	for path, want := range map[string]any{
		"trigger.mission.tags.1": "b",
		"trigger.to":             float64(3),
		"trigger.mission.status": statusOpen,
	} {
		if got, ok := wc.Get(path); !ok || got != want {
			t.Errorf("Get(%s) = %v, %t; want %v", path, got, ok, want)
		}
	}

	for _, path := range []string{"trigger.nope", "trigger.mission.tags.5", "trigger.to.x"} {
		if got, ok := wc.Get(path); ok {
			t.Errorf("Get(%s) = %v, want none", path, got)
		}
	}

	if err := wc.Set("vars.a.b", []string{"x"}); err != nil {
		t.Fatal(err)
	}

	if got, _ := wc.Get("vars.a.b.0"); got != "x" {
		t.Errorf("Get(vars.a.b.0) = %v", got)
	}

	if err := wc.Set("trigger.to.x", 1); !errors.Is(err, domain.ErrWorkflowValue) {
		t.Errorf("Set below a number: error = %v", err)
	}

	if err := wc.Set("a..b", 1); !errors.Is(err, domain.ErrWorkflowValue) {
		t.Errorf("Set(bad path): error = %v", err)
	}
}

func TestWorkflowValue_Resolve(t *testing.T) {
	t.Parallel()

	wc := testContext(t)
	tmpl := "{{trigger.callsign}} to {{ trigger.to }} on {{trigger.mission.tags}}{{trigger.nope}}"

	if got, err := (domain.WorkflowValue{Template: &tmpl}).ResolveString(wc); err != nil || got != `RTW to 3 on ["a","b"]` {
		t.Errorf("template = %q, %v", got, err)
	}

	id, _ := wc.Get("trigger.mission.id")
	if got, err := domain.RefValue("trigger.mission").ResolveID(wc); err != nil || got != id {
		t.Errorf("ResolveID(mission) = %v, %v; want %v", got, err, id)
	}

	if _, err := domain.RefValue("trigger.nope").Resolve(wc); !errors.Is(err, domain.ErrWorkflowValue) {
		t.Errorf("Resolve(missing ref) error = %v", err)
	}

	if _, err := domain.LiteralValue("x").ResolveID(wc); !errors.Is(err, domain.ErrWorkflowValue) {
		t.Errorf("ResolveID(text) error = %v", err)
	}

	if err := (domain.WorkflowValue{Ref: "a", Template: &tmpl}).Validate(); err == nil {
		t.Error("a ref and a template validated")
	}
}

func TestCompareFilter(t *testing.T) {
	t.Parallel()

	wc := testContext(t)

	for name, tc := range map[string]struct {
		params string
		want   bool
	}{
		"eq number text": {`{"left":{"ref":"trigger.to"},"op":"eq","right":{"value":"3"}}`, true},
		"ne":             {`{"left":{"ref":"trigger.to"},"op":"ne","right":{"value":3}}`, false},
		"lt":             {`{"left":{"ref":"trigger.to"},"op":"lt","right":{"value":10}}`, true},
		"ge text":        {`{"left":{"ref":"trigger.callsign"},"op":"ge","right":{"value":"RTW"}}`, true},
		"gt nil":         {`{"left":{"ref":"trigger.nope"},"op":"gt","right":{"value":1}}`, false},
		"in":             {`{"left":{"ref":"trigger.to"},"op":"in","right":{"value":[1,3]}}`, true},
		"not in":         {`{"left":{"ref":"trigger.to"},"op":"not_in","right":{"value":[1,3]}}`, false},
		"contains list":  {`{"left":{"ref":"trigger.mission.tags"},"op":"contains","right":{"value":"b"}}`, true},
		"contains text":  {`{"left":{"ref":"trigger.mission.occurred_event"},"op":"contains","right":{"value":"ir"}}`, true},
		"empty":          {`{"left":{"ref":"trigger.blank"},"op":"empty"}`, true},
		"empty missing":  {`{"left":{"ref":"trigger.nope"},"op":"empty"}`, true},
		"not empty":      {`{"left":{"ref":"trigger.mission.tags"},"op":"not_empty"}`, true},
		"template":       {`{"left":{"template":"{{trigger.callsign}}-{{trigger.to}}"},"right":{"value":"RTW-3"}}`, true},
	} {
		n, err := domain.DecodeWorkflowNode(domain.FilterCompare, json.RawMessage(tc.params))
		if err != nil {
			t.Errorf("%s: decode: %v", name, err)

			continue
		}

		f, ok := n.(domain.WorkflowFilter)
		if !ok {
			t.Fatalf("%s: %T is no filter", name, n)
		}

		got, err := f.Evaluate(wc)
		if err != nil || got != tc.want {
			t.Errorf("%s: Evaluate() = %t, %v; want %t", name, got, err, tc.want)
		}
	}

	if _, err := domain.DecodeWorkflowNode(domain.FilterCompare, json.RawMessage(`{"op":"like"}`)); !errors.Is(err, domain.ErrInvalidWorkflow) {
		t.Errorf("unknown operator: error = %v", err)
	}
}
