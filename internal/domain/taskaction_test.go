package domain_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/testutil"
)

func TestWebhookTaskActionValidate(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		action  domain.WebhookTaskAction
		wantErr string
	}{
		{name: "minimal", action: domain.WebhookTaskAction{URL: " https://example.com/hook "}},
		{name: "no URL", action: domain.WebhookTaskAction{}, wantErr: "needs a URL"},
		{name: "scheme", action: domain.WebhookTaskAction{URL: "ftp://example.com"}, wantErr: "http or https"},
		{name: "no host", action: domain.WebhookTaskAction{URL: "http:///x"}, wantErr: "needs a host"},
		{name: "credentials", action: domain.WebhookTaskAction{URL: "https://u:p@example.com"}, wantErr: "credentials"}, //nolint:gosec // G101: the test checks that URL credentials are rejected
		{name: "method", action: domain.WebhookTaskAction{URL: webhookURL, Method: "DELETE"}, wantErr: "method"},
		{
			name:    "host header",
			action:  domain.WebhookTaskAction{URL: webhookURL, Headers: []domain.TaskActionHeader{{Name: "host", Value: "y"}}},
			wantErr: "cannot be set",
		},
		{
			name:    "header name",
			action:  domain.WebhookTaskAction{URL: webhookURL, Headers: []domain.TaskActionHeader{{Name: "a b", Value: "y"}}},
			wantErr: "invalid",
		},
		{
			name:    "header value",
			action:  domain.WebhookTaskAction{URL: webhookURL, Headers: []domain.TaskActionHeader{{Name: "X", Value: "a\r\nB: c"}}},
			wantErr: "invalid or too long",
		},
		{
			name: "duplicate header",
			action: domain.WebhookTaskAction{URL: webhookURL, Headers: []domain.TaskActionHeader{
				{Name: "x-a", Value: "1"}, {Name: "X-A", Value: "2"},
			}},
			wantErr: "twice",
		},
		{name: "body template", action: domain.WebhookTaskAction{URL: webhookURL, Body: "{{ bad path }}"}, wantErr: "body"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			a := tt.action

			err := a.Validate()
			if tt.wantErr == "" {
				if err != nil {
					t.Fatal(err)
				}

				if a.Method != http.MethodPost || a.URL != "https://example.com/hook" {
					t.Errorf("normalized %+v", a)
				}

				return
			}

			if err == nil || !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("Validate() = %v, want %q", err, tt.wantErr)
			}
		})
	}
}

func TestTaskActionEncodingAndSecrets(t *testing.T) {
	t.Parallel()

	a := &domain.WebhookTaskAction{URL: webhookURL, Method: "PUT", Headers: []domain.TaskActionHeader{
		{Name: "X-Plain", Value: "p"}, {Name: "Authorization", Value: authBearerSecret, Secret: true},
	}}

	public, secrets := domain.SplitTaskActionSecrets(a)
	if secrets["Authorization"] != authBearerSecret || len(secrets) != 1 {
		t.Fatalf("secrets %v", secrets)
	}

	if a.Headers[1].Value != authBearerSecret {
		t.Error("splitting changed the original")
	}

	data, err := domain.EncodeTaskAction(public)
	if err != nil {
		t.Fatal(err)
	}

	if strings.Contains(string(data), authBearerSecret) || !strings.Contains(string(data), `"kind":"webhook"`) {
		t.Errorf("encoded %s", data)
	}

	decoded, err := domain.DecodeTaskAction(data)
	if err != nil {
		t.Fatal(err)
	}

	restored := testutil.As[*domain.WebhookTaskAction](t, domain.WithTaskActionSecrets(decoded, secrets))
	if restored.Headers[1].Value != authBearerSecret || restored.Headers[0].Value != "p" || restored.Method != http.MethodPut {
		t.Errorf("restored %+v", restored)
	}

	for _, bad := range []string{`{"kind":"nope","params":{}}`, `{"kind":"webhook","params":{"url":"x","extra":1}}`, `[`} {
		if _, err := domain.DecodeTaskAction([]byte(bad)); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("DecodeTaskAction(%s) = %v, want ErrInvalid", bad, err)
		}
	}

	if a, err := domain.DecodeTaskAction(nil); a != nil || err != nil {
		t.Errorf("DecodeTaskAction(nil) = %v, %v", a, err)
	}
}

func TestWebhookRequest(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC)
	task := domain.Task{ID: "t1", MissionID: "m1", Name: "Pump"}
	mission := domain.Mission{ID: "m1", OccurredEvent: eventFire}

	a := &domain.WebhookTaskAction{URL: webhookURL, Body: "{{task.name}} at {{mission.occurred_event}} by {{execution.by}}"}
	if err := a.Validate(); err != nil {
		t.Fatal(err)
	}

	req, err := a.Request(task, mission, "jdoe", at)
	if err != nil {
		t.Fatal(err)
	}

	if string(req.Body) != "Pump at Fire by jdoe" || req.Method != http.MethodPost || len(req.Headers) != 0 {
		t.Errorf("request %+v", req)
	}

	// Without a body: task, mission and execution as JSON.
	req, err = (&domain.WebhookTaskAction{URL: webhookURL, Method: "POST"}).Request(task, mission, "jdoe", at)
	if err != nil {
		t.Fatal(err)
	}

	var body map[string]map[string]any
	if err := json.Unmarshal(req.Body, &body); err != nil {
		t.Fatal(err)
	}

	if body["task"]["name"] != "Pump" || body["mission"]["id"] != "m1" ||
		body["execution"]["at"] != "2026-11-23T10:00:00Z" || req.Headers[0].Value != "application/json" {
		t.Errorf("default body %s, headers %v", req.Body, req.Headers)
	}

	// GET sends no body.
	req, err = (&domain.WebhookTaskAction{URL: webhookURL, Method: "GET"}).Request(task, mission, "jdoe", at)
	if err != nil || req.Body != nil {
		t.Errorf("GET request %+v, %v", req, err)
	}
}

func TestCreateTaskWebhookParams(t *testing.T) {
	t.Parallel()

	node := func(params string) error {
		var g domain.WorkflowGraph
		if err := json.Unmarshal([]byte(`{"nodes":[
 {"id":"t","kind":"task_created","position":{"x":0,"y":0}},
 {"id":"c","kind":"create_task","params":`+params+`,"position":{"x":0,"y":0}}
],"edges":[{"from":"t","port":"next","to":"c"}]}`), &g); err != nil {
			return err
		}

		return domain.CompileWorkflow(&domain.Workflow{Name: "test", Enabled: true, Graph: g})
	}
	for params, want := range map[string]string{
		`{"name":"x","webhook_url":"https://x.org/{{trigger.mission.id}}","webhook_secret_headers":"Authorization: Bearer x"}`: "",
		`{"name":"x","webhook_url":"{{vars.url}}"}`:                                  "",
		`{"name":"x","webhook_body":"y"}`:                                            "required for the other webhook parameters",
		`{"name":"x","webhook_url":"https://x.org","webhook_headers":"no colon"}`:    "Name: value",
		`{"name":"x","webhook_url":"https://x.org","webhook_method":"delete"}`:       "method",
		`{"name":"x","webhook_url":"https://x.org","webhook_body":"{{ bad path }}"}`: "body",
	} {
		err := node(params)
		switch {
		case want == "" && err != nil:
			t.Errorf("%s: %v", params, err)
		case want != "" && (err == nil || !strings.Contains(err.Error(), want)):
			t.Errorf("%s: error %v, want %q", params, err, want)
		}
	}
}
