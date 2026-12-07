package domain

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// The task action kinds.
const (
	TaskActionKindWebhook = "webhook"
)

// Task action limits.
const (
	MaxWebhookURLLength   = 2000
	MaxWebhookHeaders     = 20
	MaxWebhookHeaderValue = 4000
	MaxWebhookBodyLength  = 10000
	// MaxTaskActionError bounds the error message kept of a run.
	MaxTaskActionError = 1000
)

// Errors of task actions. Each wraps ErrConflict.
var (
	// ErrTaskHasNoAction means the task is a plain task: there is nothing to
	// execute.
	ErrTaskHasNoAction = fmt.Errorf("%w: the task has no action", ErrConflict)
	// ErrTaskActionRunning means a run of the task's action is in progress.
	ErrTaskActionRunning = fmt.Errorf("%w: the task's action is running", ErrConflict)
	// ErrTaskActionFinal means the task's action already ran successfully,
	// or that an action task is done only by executing it: done cannot be
	// set or cleared by hand.
	ErrTaskActionFinal = fmt.Errorf("%w: the task's action is executed once and cannot be undone", ErrConflict)
	// ErrTaskArchived means the task is archived.
	ErrTaskArchived = fmt.Errorf("%w: the task is archived", ErrConflict)
)

// TaskAction is what executing a task does. Each kind is a type registered
// in taskActionKinds; only workflows give a task an action, and it never
// changes afterwards.
type TaskAction interface {
	// Kind is the kind of the action, the key of its type.
	Kind() string
	// Validate returns an error unless the action is valid. It may
	// normalize it.
	Validate() error
}

// taskActionKinds creates an empty action of each kind.
var taskActionKinds = map[string]func() TaskAction{
	TaskActionKindWebhook: func() TaskAction { return &WebhookTaskAction{} },
}

// TaskActionKinds returns the kinds of task actions, sorted.
func TaskActionKinds() []string {
	kinds := make([]string, 0, len(taskActionKinds))
	for k := range taskActionKinds {
		kinds = append(kinds, k)
	}

	slices.Sort(kinds)

	return kinds
}

// taskActionEnvelope is the stored form of an action: its kind and its
// fields.
type taskActionEnvelope struct {
	Kind   string          `json:"kind"`
	Params json.RawMessage `json:"params"`
}

// EncodeTaskAction returns a as JSON ({"kind": ..., "params": {...}}), nil
// for no action.
func EncodeTaskAction(a TaskAction) ([]byte, error) {
	if a == nil {
		return nil, nil
	}

	params, err := json.Marshal(a)
	if err != nil {
		return nil, fmt.Errorf("encoding task action: %w", err)
	}

	out, err := json.Marshal(taskActionEnvelope{Kind: a.Kind(), Params: params})
	if err != nil {
		return nil, fmt.Errorf("encoding task action: %w", err)
	}

	return out, nil
}

// DecodeTaskAction returns the action encoded by EncodeTaskAction, nil for
// empty or null data. It validates the action.
func DecodeTaskAction(data []byte) (TaskAction, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}

	var env taskActionEnvelope
	if err := json.Unmarshal(trimmed, &env); err != nil {
		return nil, fmt.Errorf("%w: task action: %w", ErrInvalid, err)
	}

	newAction, ok := taskActionKinds[env.Kind]
	if !ok {
		return nil, fmt.Errorf("%w: unknown task action kind %q", ErrInvalid, env.Kind)
	}

	a := newAction()
	dec := json.NewDecoder(bytes.NewReader(env.Params))
	dec.DisallowUnknownFields()

	if err := dec.Decode(a); err != nil {
		return nil, fmt.Errorf("%w: task action %s: %w", ErrInvalid, env.Kind, err)
	}

	if err := a.Validate(); err != nil {
		return nil, err
	}

	return a, nil
}

// TaskActionSecrets is an optional interface of actions holding secret
// values, which are stored apart from the task (and its audit trail) and
// never returned by the API.
type TaskActionSecrets interface {
	TaskAction
	// SplitSecrets returns a copy of the action without its secret values
	// and the values, by key.
	SplitSecrets() (TaskAction, map[string]string)
	// WithSecrets returns a copy of the action with the secret values
	// restored.
	WithSecrets(secrets map[string]string) TaskAction
}

// SplitTaskActionSecrets returns a without its secret values and the values
// (nil if it holds none).
func SplitTaskActionSecrets(a TaskAction) (TaskAction, map[string]string) {
	if s, ok := a.(TaskActionSecrets); ok {
		return s.SplitSecrets()
	}

	return a, nil
}

// WithTaskActionSecrets returns a with the secret values restored.
func WithTaskActionSecrets(a TaskAction, secrets map[string]string) TaskAction {
	if s, ok := a.(TaskActionSecrets); ok && len(secrets) > 0 {
		return s.WithSecrets(secrets)
	}

	return a
}

// TaskActionStatus is the state of a run of a task's action.
type TaskActionStatus string

// The run states.
const (
	TaskActionRunning   TaskActionStatus = "running"
	TaskActionSucceeded TaskActionStatus = "succeeded"
	TaskActionFailed    TaskActionStatus = "failed"
)

// TaskActionRun is the last run of a task's action.
type TaskActionRun struct {
	Status TaskActionStatus `json:"status"`
	// At is when the run started, By who started it.
	At time.Time `json:"at"`
	By string    `json:"by"`
	// FinishedAt is nil while the run is in progress.
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	// HTTPStatus is the status code a webhook answered with, 0 for none.
	HTTPStatus int `json:"http_status,omitempty"`
	// Error tells why a run failed.
	Error string `json:"error,omitempty"`
}

// TaskActionResult is the outcome of executing an action.
type TaskActionResult struct {
	// HTTPStatus is the status code a webhook answered with, 0 for none.
	HTTPStatus int
}

// TaskActionError is a failed run of an action, with what is known of it.
type TaskActionError struct {
	// HTTPStatus is the status code a webhook answered with, 0 for none.
	HTTPStatus int
	Err        error
}

func (e *TaskActionError) Error() string { return e.Err.Error() }

func (e *TaskActionError) Unwrap() error { return e.Err }

// TaskActionHeader is a header a webhook sends.
type TaskActionHeader struct {
	Name  string `json:"name"`
	Value string `json:"value"`
	// Secret values are stored apart and never returned.
	Secret bool `json:"secret,omitempty"`
}

// WebhookTaskAction sends an HTTP request. Body is a template rendered when
// the task is executed (see TaskActionContext); an empty body sends the
// task and mission as JSON (except for GET, which sends none).
type WebhookTaskAction struct {
	URL     string             `json:"url"`
	Method  string             `json:"method,omitempty"`
	Headers []TaskActionHeader `json:"headers,omitempty"`
	Body    string             `json:"body,omitempty"`
}

// webhookMethods are the methods a webhook may use.
var webhookMethods = []string{http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodGet}

// WebhookMethods returns the methods a webhook may use, the default first.
func WebhookMethods() []string { return slices.Clone(webhookMethods) }

// forbiddenWebhookHeaders are set by the HTTP client itself.
var forbiddenWebhookHeaders = []string{
	"Host", "Content-Length", "Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization",
	"Proxy-Connection", "Te", "Trailer", "Transfer-Encoding", "Upgrade",
}

// Kind implements TaskAction.
func (*WebhookTaskAction) Kind() string { return TaskActionKindWebhook }

// Validate implements TaskAction.
func (a *WebhookTaskAction) Validate() error {
	a.URL = strings.TrimSpace(a.URL)
	if err := ValidateWebhookURL(a.URL); err != nil {
		return err
	}

	a.Method = strings.ToUpper(strings.TrimSpace(a.Method))
	if a.Method == "" {
		a.Method = http.MethodPost
	}

	if !slices.Contains(webhookMethods, a.Method) {
		return fmt.Errorf("%w: webhook method %q is not one of %s", ErrInvalid, a.Method, strings.Join(webhookMethods, ", "))
	}

	if len(a.Headers) > MaxWebhookHeaders {
		return fmt.Errorf("%w: a webhook has at most %d headers", ErrInvalid, MaxWebhookHeaders)
	}

	seen := map[string]bool{}

	for i, h := range a.Headers {
		name := http.CanonicalHeaderKey(strings.TrimSpace(h.Name))
		if !validHeaderName(name) {
			return fmt.Errorf("%w: webhook header name %q is invalid", ErrInvalid, h.Name)
		}

		if slices.Contains(forbiddenWebhookHeaders, name) {
			return fmt.Errorf("%w: webhook header %s cannot be set", ErrInvalid, name)
		}

		if seen[name] {
			return fmt.Errorf("%w: webhook header %s is set twice", ErrInvalid, name)
		}

		seen[name] = true
		if utf8.RuneCountInString(h.Value) > MaxWebhookHeaderValue || strings.ContainsAny(h.Value, "\r\n\x00") {
			return fmt.Errorf("%w: the value of webhook header %s is invalid or too long", ErrInvalid, name)
		}

		a.Headers[i].Name = name
	}

	if utf8.RuneCountInString(a.Body) > MaxWebhookBodyLength {
		return fmt.Errorf("%w: a webhook body is at most %d characters", ErrInvalid, MaxWebhookBodyLength)
	}

	if err := ValidateWorkflowTemplate(a.Body); err != nil {
		return fmt.Errorf("%w: webhook body: %w", ErrInvalid, err)
	}

	return nil
}

// ValidateWebhookURL returns an error unless u is an absolute http(s) URL
// without credentials.
func ValidateWebhookURL(u string) error {
	if u == "" {
		return fmt.Errorf("%w: a webhook needs a URL", ErrInvalid)
	}

	if utf8.RuneCountInString(u) > MaxWebhookURLLength {
		return fmt.Errorf("%w: a webhook URL is at most %d characters", ErrInvalid, MaxWebhookURLLength)
	}

	parsed, err := url.Parse(u)
	if err != nil {
		return fmt.Errorf("%w: webhook URL: %w", ErrInvalid, err)
	}

	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return fmt.Errorf("%w: a webhook URL must be http or https", ErrInvalid)
	}

	if parsed.Hostname() == "" {
		return fmt.Errorf("%w: a webhook URL needs a host", ErrInvalid)
	}

	if parsed.User != nil {
		return fmt.Errorf("%w: a webhook URL cannot contain credentials; use a header", ErrInvalid)
	}

	return nil
}

func validHeaderName(name string) bool {
	if name == "" || len(name) > 200 {
		return false
	}

	for _, r := range name {
		// RFC 9110 token characters.
		if r > 0x7e || r <= 0x20 || strings.ContainsRune(`"(),/:;<=>?@[\]{}`, r) {
			return false
		}
	}

	return true
}

// SplitSecrets implements TaskActionSecrets: the values of secret headers,
// by header name.
func (a *WebhookTaskAction) SplitSecrets() (TaskAction, map[string]string) {
	out := *a
	out.Headers = slices.Clone(a.Headers)

	var secrets map[string]string

	for i, h := range out.Headers {
		if !h.Secret {
			continue
		}

		if secrets == nil {
			secrets = map[string]string{}
		}

		secrets[h.Name] = h.Value
		out.Headers[i].Value = ""
	}

	return &out, secrets
}

// WithSecrets implements TaskActionSecrets.
func (a *WebhookTaskAction) WithSecrets(secrets map[string]string) TaskAction {
	out := *a

	out.Headers = slices.Clone(a.Headers)
	for i, h := range out.Headers {
		if v, ok := secrets[h.Name]; ok && h.Secret {
			out.Headers[i].Value = v
		}
	}

	return &out
}

// WebhookRequest is the request a webhook sends.
type WebhookRequest struct {
	Method  string
	URL     string
	Headers []TaskActionHeader
	Body    []byte
}

// TaskActionContext returns the values the templates of an action see:
// task, mission and execution (by, at).
func TaskActionContext(t Task, m Mission, actor string, at time.Time) *WorkflowContext {
	return &WorkflowContext{data: normalizeMap(map[string]any{
		ctxKeyTask:    TaskContext(t),
		ctxKeyMission: MissionContext(m),
		"execution":   map[string]any{"by": actor, "at": formatContextTime(at)},
	})}
}

// Request returns the request a executes for the task t of the mission m,
// by actor at the time at. a must hold its secret values.
func (a *WebhookTaskAction) Request(t Task, m Mission, actor string, at time.Time) (WebhookRequest, error) {
	req := WebhookRequest{Method: a.Method, URL: a.URL, Headers: slices.Clone(a.Headers)}
	if req.Method == "" {
		req.Method = http.MethodPost
	}

	wc := TaskActionContext(t, m, actor, at)

	switch {
	case a.Body != "":
		req.Body = []byte(RenderWorkflowTemplate(a.Body, wc))
	case req.Method != http.MethodGet:
		body, err := json.Marshal(wc.Data())
		if err != nil {
			return WebhookRequest{}, fmt.Errorf("encoding webhook body: %w", err)
		}

		req.Body = body
		if !req.hasHeader("Content-Type") {
			req.Headers = append(req.Headers, TaskActionHeader{Name: "Content-Type", Value: "application/json"})
		}
	}

	return req, nil
}

func (r WebhookRequest) hasHeader(name string) bool {
	return slices.ContainsFunc(r.Headers, func(h TaskActionHeader) bool { return strings.EqualFold(h.Name, name) })
}

// TruncateTaskActionError returns err's message cut to MaxTaskActionError
// characters.
func TruncateTaskActionError(err error) string {
	if err == nil {
		return ""
	}

	msg := err.Error()
	if utf8.RuneCountInString(msg) <= MaxTaskActionError {
		return msg
	}

	return string([]rune(msg)[:MaxTaskActionError]) + "…"
}

// IsTaskActionError reports whether err is a failed run (TaskActionError)
// and returns it.
func IsTaskActionError(err error) (*TaskActionError, bool) {
	var ae *TaskActionError

	ok := errors.As(err, &ae)

	return ae, ok
}
