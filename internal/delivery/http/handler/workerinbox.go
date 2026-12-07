package handler

import (
	"encoding/json"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// WorkerInboxRowResponse is the JSON representation of a worker inbox row:
// an event that may start workflows, with the runs it started.
type WorkerInboxRowResponse struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	// Payload is the event as recorded when it happened.
	Payload json.RawMessage `json:"payload"`
	Actor   string          `json:"actor"`
	// Depth is the workflow cascade depth of the change: 0 for a change by
	// a user.
	Depth        int                      `json:"depth"`
	OrderKey     *string                  `json:"order_key"`
	Status       string                   `json:"status"`
	ClaimedBy    *string                  `json:"claimed_by"`
	ClaimedUntil *string                  `json:"claimed_until"`
	Attempts     int                      `json:"attempts"`
	CreatedAt    string                   `json:"created_at"`
	FailedAt     *string                  `json:"failed_at"`
	Error        *string                  `json:"error"`
	Runs         []WorkerInboxRunResponse `json:"runs"`
}

// WorkerInboxRunResponse is a run of a worker inbox row: one workflow.
type WorkerInboxRunResponse struct {
	// WorkflowID and WorkflowName name the workflow; the name is null if
	// unknown.
	WorkflowID   string                `json:"workflow_id"`
	WorkflowName *string               `json:"workflow_name"`
	Status       string                `json:"status"`
	Steps        []domain.InboxRunStep `json:"steps"`
	Error        *string               `json:"error"`
	StartedAt    *string               `json:"started_at"`
	FinishedAt   *string               `json:"finished_at"`
}

// WorkerInboxHandler serves the /api/v1/worker-inbox routes.
type WorkerInboxHandler struct {
	inbox WorkerInboxService
}

// NewWorkerInboxHandler creates a WorkerInboxHandler.
func NewWorkerInboxHandler(inbox WorkerInboxService) *WorkerInboxHandler {
	return &WorkerInboxHandler{inbox: inbox}
}

// List returns a page of inbox rows, newest first, filtered by the status
// and kind query parameters (before, limit).
func (h *WorkerInboxHandler) List(c *gin.Context) {
	p, ok := parsePage(c)
	if !ok {
		return
	}

	rows, next, err := h.inbox.List(c.Request.Context(), domain.InboxFilter{
		Status: domain.InboxStatus(c.Query("status")), Kind: c.Query("kind"), Page: p,
	})
	if err != nil {
		writeError(c, err)
		return
	}

	resp := make([]WorkerInboxRowResponse, 0, len(rows))
	for _, r := range rows {
		resp = append(resp, toWorkerInboxRowResponse(r))
	}

	writeList(c, "rows", resp, next)
}

// Get returns the inbox row with the id path parameter.
func (h *WorkerInboxHandler) Get(c *gin.Context) {
	row, err := h.inbox.Get(c.Request.Context(), c.Param("id"))
	if err != nil {
		writeError(c, err)
		return
	}

	c.JSON(http.StatusOK, toWorkerInboxRowResponse(row))
}

// Dismiss deletes the failed inbox row with the id path parameter.
func (h *WorkerInboxHandler) Dismiss(c *gin.Context) {
	if err := h.inbox.Dismiss(c.Request.Context(), c.Param("id")); err != nil {
		writeError(c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

// Retry hands the failed inbox row with the id path parameter to the
// workers again and returns it as handed over.
func (h *WorkerInboxHandler) Retry(c *gin.Context) {
	row, err := h.inbox.Retry(c.Request.Context(), c.Param("id"))
	if err != nil {
		writeError(c, err)
		return
	}

	c.JSON(http.StatusOK, toWorkerInboxRowResponse(row))
}

func toWorkerInboxRowResponse(r domain.InboxRow) WorkerInboxRowResponse {
	resp := WorkerInboxRowResponse{
		ID: r.ID, Kind: r.Kind, Payload: json.RawMessage(r.Payload), Actor: r.Actor, Depth: r.Depth,
		OrderKey: optionalString(r.OrderKey), Status: string(r.Status), ClaimedBy: optionalString(r.ClaimedBy),
		ClaimedUntil: optionalTime(r.ClaimedUntil), Attempts: r.Attempts, CreatedAt: formatTime(r.CreatedAt),
		FailedAt: optionalTime(r.FailedAt), Error: optionalString(r.Error),
		Runs: make([]WorkerInboxRunResponse, 0, len(r.Runs)),
	}
	if len(resp.Payload) == 0 {
		resp.Payload = json.RawMessage("{}")
	}

	for _, run := range r.Runs {
		steps := run.Steps
		if steps == nil {
			steps = []domain.InboxRunStep{}
		}

		resp.Runs = append(resp.Runs, WorkerInboxRunResponse{
			WorkflowID: run.Target, WorkflowName: optionalString(run.TargetName), Status: string(run.Status),
			Steps: steps, Error: optionalString(run.Error),
			StartedAt: optionalTime(run.StartedAt), FinishedAt: optionalTime(run.FinishedAt),
		})
	}

	return resp
}
