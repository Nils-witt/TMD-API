package usecase

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// maxWorkflowName bounds a workflow's name.
const maxWorkflowName = 200

// WorkflowRepository persists the workflows. Writes are attributed to the
// actor in the context (domain.ErrNoActor without one).
type WorkflowRepository interface {
	// List returns a page of the active workflows, newest first.
	List(ctx context.Context, p domain.Page) ([]domain.Workflow, error)
	// ListEnabled returns every active, enabled workflow, oldest first.
	ListEnabled(ctx context.Context) ([]domain.Workflow, error)
	Get(ctx context.Context, id string) (domain.Workflow, error)
	Create(ctx context.Context, w domain.Workflow) (domain.Workflow, error)
	// Update changes the workflow with id as fn decides, locked while fn
	// runs.
	Update(ctx context.Context, id string, fn func(*domain.Workflow) error) (domain.Workflow, error)
	Delete(ctx context.Context, id string) error
}

// WorkflowEngineStore is what the workflow engine reads and keeps: its
// cursor in the audit log, the audit log itself and the tasks becoming due.
type WorkflowEngineStore interface {
	// Cursor returns the last audit entry the engine handled, empty if it
	// never ran.
	Cursor(ctx context.Context) (string, error)
	// InitCursor records id as the cursor unless one is recorded already,
	// and returns the cursor recorded.
	InitCursor(ctx context.Context, id string) (string, error)
	// AdvanceCursor moves the cursor from from to to, failing with
	// ErrWorkflowCursorMoved if it is no longer at from: another instance
	// handled the entries.
	AdvanceCursor(ctx context.Context, from, to string) error
	// LatestAuditID returns the newest audit entry's id, empty if none.
	LatestAuditID(ctx context.Context) (string, error)
	// AuditAfter returns at most limit audit entries of the entity types
	// types with an id above after and below before (either empty for no
	// bound), oldest first.
	AuditAfter(ctx context.Context, after, before string, types []domain.EntityType, limit int) ([]domain.AuditEntry, error)
	// DueTasks returns the tasks that become due after from, up to and
	// including to: neither done nor archived, of a mission that is not
	// closed, scheduled after they were last changed.
	DueTasks(ctx context.Context, from, to time.Time) ([]domain.Task, error)
	// NextDue returns the earliest time after after at which a task becomes
	// due, nil if none will.
	NextDue(ctx context.Context, after time.Time) (*time.Time, error)
}

// ErrWorkflowCursorMoved is returned by WorkflowEngineStore.AdvanceCursor
// when the cursor is not where the engine left it.
var ErrWorkflowCursorMoved = errors.New("workflow cursor moved by another instance")

// WorkflowEngineState is the state of the workflow engine shared by the
// instances of a cluster, so whichever runs the engine carries on where the
// one before stopped.
type WorkflowEngineState interface {
	// SetCause records that a workflow run at the cascade depth depth
	// changed entity ("<table>/<id>"), remembered for ttl.
	SetCause(ctx context.Context, entity string, depth int, ttl time.Duration) error
	// Cause returns the cascade depth recorded for entity; ok is false if
	// none is.
	Cause(ctx context.Context, entity string) (depth int, ok bool, err error)
	// DueChecked returns the time up to which due tasks were handled; ok is
	// false if never.
	DueChecked(ctx context.Context) (t time.Time, ok bool, err error)
	SetDueChecked(ctx context.Context, t time.Time) error
}

// WorkflowService manages the workflows.
type WorkflowService struct {
	repo WorkflowRepository
}

// NewWorkflowService creates a WorkflowService.
func NewWorkflowService(repo WorkflowRepository) *WorkflowService {
	return &WorkflowService{repo: repo}
}

// WorkflowPatch is a change of a workflow.
type WorkflowPatch struct {
	Name    Field[string]
	Enabled Field[bool]
	Graph   Field[domain.WorkflowGraph]
}

// Catalog returns the node kinds workflows are built from and the operators
// of compare filters.
func (s *WorkflowService) Catalog() ([]domain.WorkflowNodeType, []domain.WorkflowCompareOp) {
	return domain.WorkflowNodeTypes(), domain.WorkflowCompareOps()
}

// List returns a page of workflows, newest first, and the cursor of the next
// page (empty on the last one).
func (s *WorkflowService) List(ctx context.Context, p domain.Page) ([]domain.Workflow, string, error) {
	p, want, err := normalizePage(p)
	if err != nil {
		return nil, "", err
	}
	ws, err := s.repo.List(ctx, p)
	if err != nil {
		return nil, "", fmt.Errorf("listing workflows: %w", err)
	}
	ws, next := pageOf(ws, want, func(w domain.Workflow) string { return w.ID })
	return ws, next, nil
}

// Get returns the workflow with the UUID id.
func (s *WorkflowService) Get(ctx context.Context, id string) (domain.Workflow, error) {
	if err := requireID(id); err != nil {
		return domain.Workflow{}, err
	}
	w, err := s.repo.Get(ctx, id)
	if err != nil {
		return domain.Workflow{}, fmt.Errorf("loading workflow %q: %w", id, err)
	}
	return w, nil
}

// Create adds a workflow. Its graph is validated and stored in its
// canonical form.
func (s *WorkflowService) Create(ctx context.Context, w domain.Workflow) (domain.Workflow, error) {
	w = domain.Workflow{Name: strings.TrimSpace(w.Name), Enabled: w.Enabled, Graph: w.Graph}
	if err := validateWorkflow(&w); err != nil {
		return domain.Workflow{}, err
	}
	w, err := s.repo.Create(ctx, w)
	if err != nil {
		return domain.Workflow{}, fmt.Errorf("creating workflow: %w", err)
	}
	return w, nil
}

// Update changes the workflow with the UUID id.
func (s *WorkflowService) Update(ctx context.Context, id string, p WorkflowPatch) (domain.Workflow, error) {
	if err := requireID(id); err != nil {
		return domain.Workflow{}, err
	}
	w, err := s.repo.Update(ctx, id, func(w *domain.Workflow) error {
		p.Name.apply(&w.Name)
		p.Enabled.apply(&w.Enabled)
		p.Graph.apply(&w.Graph)
		w.Name = strings.TrimSpace(w.Name)
		return validateWorkflow(w)
	})
	if err != nil {
		return domain.Workflow{}, fmt.Errorf("updating workflow %q: %w", id, err)
	}
	return w, nil
}

// Delete soft-deletes the workflow with the UUID id. It no longer runs.
func (s *WorkflowService) Delete(ctx context.Context, id string) error {
	if err := requireID(id); err != nil {
		return err
	}
	if err := s.repo.Delete(ctx, id); err != nil {
		return fmt.Errorf("deleting workflow %q: %w", id, err)
	}
	return nil
}

func validateWorkflow(w *domain.Workflow) error {
	if err := checkNotBlank("name", w.Name); err != nil {
		return err
	}
	if err := checkMaxLen("name", w.Name, maxWorkflowName); err != nil {
		return err
	}
	return domain.CompileWorkflow(w)
}
