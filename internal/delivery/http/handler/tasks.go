package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// TaskResponse is the JSON representation of a task.
type TaskResponse struct {
	ID          string  `json:"id"`
	Mission     string  `json:"mission"`
	Name        string  `json:"name"`
	Description string  `json:"description"`
	ScheduledAt *string `json:"scheduled_at"`
	DoneAt      *string `json:"done_at"`
	DoneBy      string  `json:"done_by"`
	ArchivedAt  *string `json:"archived_at"`
	ArchivedBy  string  `json:"archived_by"`
	// Action is null for a plain task; only workflows set it.
	Action    *TaskActionResponse    `json:"action"`
	ActionRun *TaskActionRunResponse `json:"action_run"`
	MetaResponse
}

// TaskActionResponse is the action of a task: its kind and, for a webhook,
// the request it sends. Secret header values are null.
type TaskActionResponse struct {
	Kind    string                     `json:"kind"`
	URL     string                     `json:"url,omitempty"`
	Method  string                     `json:"method,omitempty"`
	Headers []TaskActionHeaderResponse `json:"headers,omitempty"`
	Body    string                     `json:"body,omitempty"`
}

// TaskActionHeaderResponse is a header a webhook sends.
type TaskActionHeaderResponse struct {
	Name   string  `json:"name"`
	Value  *string `json:"value"`
	Secret bool    `json:"secret"`
}

// TaskActionRunResponse is the last run of a task's action.
type TaskActionRunResponse struct {
	Status     string  `json:"status"`
	At         string  `json:"at"`
	By         string  `json:"by"`
	FinishedAt *string `json:"finished_at"`
	HTTPStatus *int    `json:"http_status"`
	Error      string  `json:"error"`
}

// taskReadOnly are task fields that requests may echo back but not change.
var taskReadOnly = []string{"mission", "done_at", "done_by", "archived_at", "archived_by", "action", "action_run"}

// TasksHandler serves the /api/v1/tasks routes.
type TasksHandler struct {
	tasks TaskService
}

// NewTasksHandler creates a TasksHandler.
func NewTasksHandler(tasks TaskService) *TasksHandler {
	return &TasksHandler{tasks: tasks}
}

// List returns a page of a mission's tasks (mission, before, limit).
func (h *TasksHandler) List(c *gin.Context) {
	p, ok := parsePage(c)
	if !ok {
		return
	}
	tasks, next, err := h.tasks.List(c.Request.Context(), domain.TaskFilter{MissionID: c.Query("mission"), Page: p})
	if err != nil {
		writeError(c, err)
		return
	}
	resp := make([]TaskResponse, 0, len(tasks))
	for _, t := range tasks {
		resp = append(resp, toTaskResponse(t))
	}
	writeList(c, "tasks", resp, next)
}

// Get returns the task with the id path parameter.
func (h *TasksHandler) Get(c *gin.Context) {
	t, err := h.tasks.Get(c.Request.Context(), c.Param("id"))
	if err != nil {
		writeError(c, err)
		return
	}
	writeEntity(c, http.StatusOK, toTaskResponse(t))
}

// Create adds a task to a mission.
func (h *TasksHandler) Create(c *gin.Context) {
	d := readBody(c, modeCreate)
	if d == nil {
		return
	}
	mission := requiredField[string](d, "mission")
	name := requiredField[string](d, "name")
	description := field[string](d, "description")
	scheduled := nullableTime(d, "scheduled_at", field[*string](d, "scheduled_at"))
	if !d.finish(c) {
		return
	}
	t, err := h.tasks.Create(c.Request.Context(), domain.Task{
		MissionID: mission.Value, Name: name.Value, Description: description.Value, ScheduledAt: scheduled.Value,
	})
	if err != nil {
		writeError(c, err)
		return
	}
	writeCreated(c, "/api/v1/tasks/"+t.ID, toTaskResponse(t))
}

// Replace (PUT) replaces the name, description and scheduled time of the
// task.
func (h *TasksHandler) Replace(c *gin.Context) { h.update(c, modePut) }

// Patch (PATCH) applies a JSON merge patch to the task.
func (h *TasksHandler) Patch(c *gin.Context) { h.update(c, modePatch) }

func (h *TasksHandler) update(c *gin.Context, mode decodeMode) {
	d := readBody(c, mode)
	if d == nil {
		return
	}
	p := usecase.TaskPatch{
		Name:        field[string](d, "name"),
		Description: field[string](d, "description"),
		ScheduledAt: nullableTime(d, "scheduled_at", field[*string](d, "scheduled_at")),
	}
	if !d.finish(c, taskReadOnly...) {
		return
	}
	t, err := h.tasks.Update(c.Request.Context(), c.Param("id"), p)
	h.write(c, t, err)
}

// MarkDone (POST .../done) marks the task as done by the caller.
func (h *TasksHandler) MarkDone(c *gin.Context) {
	t, err := h.tasks.SetDone(c.Request.Context(), c.Param("id"), true)
	h.write(c, t, err)
}

// UnmarkDone (DELETE .../done) marks the task as not done.
func (h *TasksHandler) UnmarkDone(c *gin.Context) {
	t, err := h.tasks.SetDone(c.Request.Context(), c.Param("id"), false)
	h.write(c, t, err)
}

// Archive (POST .../archive) archives the task.
func (h *TasksHandler) Archive(c *gin.Context) {
	t, err := h.tasks.SetArchived(c.Request.Context(), c.Param("id"), true)
	h.write(c, t, err)
}

// Unarchive (DELETE .../archive) restores an archived task.
func (h *TasksHandler) Unarchive(c *gin.Context) {
	t, err := h.tasks.SetArchived(c.Request.Context(), c.Param("id"), false)
	h.write(c, t, err)
}

// Execute (POST .../execute) runs the task's action once; a successful run
// marks the task done. A failed run answers 200 too, with the failure in
// action_run.
func (h *TasksHandler) Execute(c *gin.Context) {
	t, err := h.tasks.Execute(c.Request.Context(), c.Param("id"))
	h.write(c, t, err)
}

func (h *TasksHandler) write(c *gin.Context, t domain.Task, err error) {
	if err != nil {
		writeError(c, err)
		return
	}
	writeEntity(c, http.StatusOK, toTaskResponse(t))
}

func toTaskResponse(t domain.Task) TaskResponse {
	return TaskResponse{
		ID: t.ID, Mission: t.MissionID, Name: t.Name, Description: t.Description,
		ScheduledAt: optionalTime(t.ScheduledAt), DoneAt: optionalTime(t.DoneAt), DoneBy: t.DoneBy,
		ArchivedAt: optionalTime(t.ArchivedAt), ArchivedBy: t.ArchivedBy,
		Action: toTaskActionResponse(t.Action), ActionRun: toTaskActionRunResponse(t.ActionRun),
		MetaResponse: toMetaResponse(t.Meta),
	}
}

func toTaskActionResponse(a domain.TaskAction) *TaskActionResponse {
	if a == nil {
		return nil
	}
	out := &TaskActionResponse{Kind: a.Kind()}
	if w, ok := a.(*domain.WebhookTaskAction); ok {
		out.URL, out.Method, out.Body = w.URL, w.Method, w.Body
		for _, hd := range w.Headers {
			r := TaskActionHeaderResponse{Name: hd.Name, Secret: hd.Secret}
			if !hd.Secret {
				r.Value = &hd.Value
			}
			out.Headers = append(out.Headers, r)
		}
	}
	return out
}

func toTaskActionRunResponse(r *domain.TaskActionRun) *TaskActionRunResponse {
	if r == nil {
		return nil
	}
	out := &TaskActionRunResponse{
		Status: string(r.Status), At: formatTime(r.At), By: r.By, FinishedAt: optionalTime(r.FinishedAt), Error: r.Error,
	}
	if r.HTTPStatus != 0 {
		out.HTTPStatus = &r.HTTPStatus
	}
	return out
}
