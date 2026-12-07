package usecase

import (
	"context"
	"fmt"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// maxInboxKind bounds the kind filter of the worker inbox list.
const maxInboxKind = 200

// InboxAdminStore reads the worker inbox and acts on its failed rows
// (InboxRepository). The rows it returns carry their runs, with the
// workflows' names.
type InboxAdminStore interface {
	// List returns the rows matching f, newest first.
	List(ctx context.Context, f domain.InboxFilter) ([]domain.InboxRow, error)
	// Get returns the row with id, or an error wrapping domain.ErrNotFound.
	Get(ctx context.Context, id string) (domain.InboxRow, error)
	// Dismiss deletes the failed row with id. It fails with
	// domain.ErrNotFound if there is none, and with domain.ErrConflict if
	// the row is not failed: pending and claimed rows belong to the workers.
	Dismiss(ctx context.Context, id string) error
	// Retry makes the failed row with id pending again, resets its failed
	// runs, hands it to the workers and returns it as reset. Its succeeded
	// runs do not run again. Errors as Dismiss.
	Retry(ctx context.Context, id string) (domain.InboxRow, error)
}

// WorkerInboxService shows the worker inbox and lets failed rows be
// dismissed or retried: the workers do not retry them on their own. The
// routes check the permissions.
type WorkerInboxService struct {
	store InboxAdminStore
}

// NewWorkerInboxService creates a WorkerInboxService.
func NewWorkerInboxService(store InboxAdminStore) *WorkerInboxService {
	return &WorkerInboxService{store: store}
}

// List returns a page of the rows matching f, newest first, and the cursor
// of the next page (empty on the last one).
func (s *WorkerInboxService) List(ctx context.Context, f domain.InboxFilter) ([]domain.InboxRow, string, error) {
	if f.Status != "" && !f.Status.Valid() {
		return nil, "", fmt.Errorf("%w: unknown status %q", ErrInvalidFilter, f.Status)
	}

	if len(f.Kind) > maxInboxKind {
		return nil, "", fmt.Errorf("%w: kind is longer than %d characters", ErrInvalidFilter, maxInboxKind)
	}

	p, want, err := normalizePage(f.Page)
	if err != nil {
		return nil, "", err
	}

	f.Page = p

	rows, err := s.store.List(ctx, f)
	if err != nil {
		return nil, "", fmt.Errorf("listing the worker inbox: %w", err)
	}

	rows, next := pageOf(rows, want, func(r domain.InboxRow) string { return r.ID })

	return rows, next, nil
}

// Get returns the row with the UUID id.
func (s *WorkerInboxService) Get(ctx context.Context, id string) (domain.InboxRow, error) {
	if err := requireID(id); err != nil {
		return domain.InboxRow{}, err
	}

	row, err := s.store.Get(ctx, id)
	if err != nil {
		return domain.InboxRow{}, fmt.Errorf("loading inbox row %q: %w", id, err)
	}

	return row, nil
}

// Dismiss deletes the failed row with the UUID id.
func (s *WorkerInboxService) Dismiss(ctx context.Context, id string) error {
	if err := requireID(id); err != nil {
		return err
	}

	if err := s.store.Dismiss(ctx, id); err != nil {
		return fmt.Errorf("dismissing inbox row %q: %w", id, err)
	}

	return nil
}

// Retry hands the failed row with the UUID id to the workers again and
// returns it as it was handed over: a worker may have run and deleted it by
// the time the caller reads it.
func (s *WorkerInboxService) Retry(ctx context.Context, id string) (domain.InboxRow, error) {
	if err := requireID(id); err != nil {
		return domain.InboxRow{}, err
	}

	row, err := s.store.Retry(ctx, id)
	if err != nil {
		return domain.InboxRow{}, fmt.Errorf("retrying inbox row %q: %w", id, err)
	}

	return row, nil
}
