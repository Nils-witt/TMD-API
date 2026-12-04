package usecase_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// adminInbox is an InboxAdminStore of rows; it records the filters asked.
type adminInbox struct {
	rows    []domain.InboxRow
	filters []domain.InboxFilter
}

func (a *adminInbox) List(_ context.Context, f domain.InboxFilter) ([]domain.InboxRow, error) {
	a.filters = append(a.filters, f)
	return a.rows[:min(len(a.rows), f.Limit)], nil
}

func (a *adminInbox) Get(context.Context, string) (domain.InboxRow, error) {
	return domain.InboxRow{}, domain.ErrNotFound
}

func (a *adminInbox) Dismiss(context.Context, string) error { return domain.ErrConflict }

func (a *adminInbox) Retry(_ context.Context, id string) (domain.InboxRow, error) {
	return domain.InboxRow{ID: id, Status: domain.InboxPending}, nil
}

func TestWorkerInboxService(t *testing.T) {
	t.Parallel()
	const (
		id1 = "0196f3a0-0000-7000-8000-000000000002"
		id2 = "0196f3a0-0000-7000-8000-000000000001"
	)
	store := &adminInbox{rows: []domain.InboxRow{{ID: id1}, {ID: id2}}}
	s := usecase.NewWorkerInboxService(store)
	ctx := t.Context()

	for _, f := range []domain.InboxFilter{
		{Status: "done"},
		{Kind: strings.Repeat("k", 201)},
		{Page: domain.Page{Before: "x"}},
		{Page: domain.Page{Limit: -1}},
	} {
		if _, _, err := s.List(ctx, f); !errors.Is(err, usecase.ErrInvalidFilter) {
			t.Errorf("List(%+v) = %v, want ErrInvalidFilter", f, err)
		}
	}
	rows, next, err := s.List(ctx, domain.InboxFilter{Status: domain.InboxFailed, Page: domain.Page{Limit: 1}})
	if err != nil || len(rows) != 1 || next != id1 {
		t.Fatalf("List = %v, %q, %v", rows, next, err)
	}
	if f := store.filters[len(store.filters)-1]; f.Status != domain.InboxFailed || f.Limit != 2 {
		t.Errorf("store asked %+v", f)
	}

	if _, err := s.Get(ctx, "nope"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("Get(bad id) = %v", err)
	}
	if err := s.Dismiss(ctx, id1); !errors.Is(err, domain.ErrConflict) {
		t.Errorf("Dismiss = %v", err)
	}
	if row, err := s.Retry(ctx, id1); err != nil || row.Status != domain.InboxPending {
		t.Errorf("Retry = %+v, %v", row, err)
	}
	if _, err := s.Retry(ctx, "nope"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("Retry(bad id) = %v", err)
	}
}
