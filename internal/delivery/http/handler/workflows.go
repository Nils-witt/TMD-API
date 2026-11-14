package handler

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// WorkflowResponse is the JSON representation of a workflow.
type WorkflowResponse struct {
	ID      string               `json:"id"`
	Name    string               `json:"name"`
	Enabled bool                 `json:"enabled"`
	Graph   domain.WorkflowGraph `json:"graph"`
	MetaResponse
}

// WorkflowCatalogResponse is the catalog of node kinds the editor builds
// workflows from.
type WorkflowCatalogResponse struct {
	Nodes []domain.WorkflowNodeType `json:"nodes"`
	// CompareOps are the operators of compare filters.
	CompareOps []domain.WorkflowCompareOp `json:"compare_ops"`
}

// WorkflowsHandler serves the /api/v1/workflows routes.
type WorkflowsHandler struct {
	workflows *usecase.WorkflowService
}

// NewWorkflowsHandler creates a WorkflowsHandler.
func NewWorkflowsHandler(workflows *usecase.WorkflowService) *WorkflowsHandler {
	return &WorkflowsHandler{workflows: workflows}
}

// Catalog returns the node kinds and compare operators.
func (h *WorkflowsHandler) Catalog(c *gin.Context) {
	nodes, ops := h.workflows.Catalog()
	c.JSON(http.StatusOK, WorkflowCatalogResponse{Nodes: nodes, CompareOps: ops})
}

// List returns a page of workflows (before, limit).
func (h *WorkflowsHandler) List(c *gin.Context) {
	p, ok := parsePage(c)
	if !ok {
		return
	}
	ws, next, err := h.workflows.List(c.Request.Context(), p)
	if err != nil {
		writeError(c, err)
		return
	}
	resp := make([]WorkflowResponse, 0, len(ws))
	for _, w := range ws {
		resp = append(resp, toWorkflowResponse(w))
	}
	writeList(c, "workflows", resp, next)
}

// Get returns the workflow with the id path parameter.
func (h *WorkflowsHandler) Get(c *gin.Context) {
	w, err := h.workflows.Get(c.Request.Context(), c.Param("id"))
	if err != nil {
		writeError(c, err)
		return
	}
	writeEntity(c, http.StatusOK, toWorkflowResponse(w))
}

// Create adds a workflow; it is enabled unless enabled is false.
func (h *WorkflowsHandler) Create(c *gin.Context) {
	d := readBody(c, modeCreate)
	if d == nil {
		return
	}
	name := requiredField[string](d, "name")
	graph := requiredField[domain.WorkflowGraph](d, "graph")
	enabled := field[bool](d, "enabled")
	if !d.finish(c) {
		return
	}
	w, err := h.workflows.Create(c.Request.Context(), domain.Workflow{
		Name: name.Value, Graph: graph.Value, Enabled: !enabled.Set || enabled.Value,
	})
	if err != nil {
		writeError(c, err)
		return
	}
	writeCreated(c, "/api/v1/workflows/"+w.ID, toWorkflowResponse(w))
}

// Replace (PUT) replaces the workflow with the id path parameter.
func (h *WorkflowsHandler) Replace(c *gin.Context) { h.update(c, modePut) }

// Patch (PATCH) applies a JSON merge patch to the workflow.
func (h *WorkflowsHandler) Patch(c *gin.Context) { h.update(c, modePatch) }

func (h *WorkflowsHandler) update(c *gin.Context, mode decodeMode) {
	d := readBody(c, mode)
	if d == nil {
		return
	}
	p := usecase.WorkflowPatch{
		Name:    field[string](d, "name"),
		Enabled: field[bool](d, "enabled"),
		Graph:   field[domain.WorkflowGraph](d, "graph"),
	}
	if !d.finish(c) {
		return
	}
	w, err := h.workflows.Update(c.Request.Context(), c.Param("id"), p)
	if err != nil {
		writeError(c, err)
		return
	}
	writeEntity(c, http.StatusOK, toWorkflowResponse(w))
}

// Delete soft-deletes the workflow with the id path parameter.
func (h *WorkflowsHandler) Delete(c *gin.Context) {
	if err := h.workflows.Delete(c.Request.Context(), c.Param("id")); err != nil {
		writeError(c, err)
		return
	}
	c.Status(http.StatusNoContent)
}

func toWorkflowResponse(w domain.Workflow) WorkflowResponse {
	g := w.Graph
	// Encode as [] rather than null, which the editor iterates.
	if g.Nodes == nil {
		g.Nodes = []domain.WorkflowGraphNode{}
	}
	if g.Edges == nil {
		g.Edges = []domain.WorkflowEdge{}
	}
	return WorkflowResponse{ID: w.ID, Name: w.Name, Enabled: w.Enabled, Graph: g, MetaResponse: toMetaResponse(w.Meta)}
}
