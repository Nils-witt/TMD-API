package usecase_test

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

type fakeAuditLog struct {
	entries []domain.AuditEntry // newest first
	got     domain.AuditFilter
	err     error
}

func (f *fakeAuditLog) List(_ context.Context, filter domain.AuditFilter) ([]domain.AuditEntry, error) {
	f.got = filter
	if f.err != nil {
		return nil, f.err
	}

	return f.entries[:min(filter.Limit, len(f.entries))], nil
}

func auditEntries(n int) []domain.AuditEntry {
	es := make([]domain.AuditEntry, n)
	for i := range es {
		es[i] = domain.AuditEntry{ID: fmt.Sprintf("0196f3a0-0000-7000-8000-%012d", n-i)}
	}

	return es
}

func TestAuditServiceList(t *testing.T) {
	t.Parallel()

	t.Run("empty", func(t *testing.T) {
		t.Parallel()

		got, next, err := usecase.NewAuditService(&fakeAuditLog{}).List(t.Context(), domain.AuditFilter{})
		if err != nil || got == nil || len(got) != 0 || next != "" {
			t.Errorf("List = %#v, %q, %v; want non-nil empty", got, next, err)
		}
	})

	tests := []struct {
		name      string
		stored    int
		limit     int
		wantLen   int
		wantQuery int
		wantNext  bool
	}{
		{name: "default limit", stored: 60, limit: 0, wantLen: usecase.DefaultAuditLimit, wantQuery: usecase.DefaultAuditLimit + 1, wantNext: true},
		{name: "capped limit", stored: 300, limit: 1000, wantLen: usecase.MaxAuditLimit, wantQuery: usecase.MaxAuditLimit + 1, wantNext: true},
		{name: "exact last page", stored: 5, limit: 5, wantLen: 5, wantQuery: 6},
		{name: "short page", stored: 3, limit: 10, wantLen: 3, wantQuery: 11},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			repo := &fakeAuditLog{entries: auditEntries(tc.stored)}

			got, next, err := usecase.NewAuditService(repo).List(t.Context(), domain.AuditFilter{Limit: tc.limit})
			if err != nil {
				t.Fatal(err)
			}

			if len(got) != tc.wantLen || repo.got.Limit != tc.wantQuery {
				t.Errorf("got %d entries (queried %d), want %d (%d)", len(got), repo.got.Limit, tc.wantLen, tc.wantQuery)
			}

			wantNext := ""
			if tc.wantNext {
				wantNext = got[len(got)-1].ID
			}

			if next != wantNext {
				t.Errorf("next = %q, want %q", next, wantNext)
			}
		})
	}

	for _, f := range []domain.AuditFilter{
		{Limit: -1},
		{EntityID: "nope"},
		{Before: "nope"},
	} {
		if _, _, err := usecase.NewAuditService(&fakeAuditLog{}).List(t.Context(), f); !errors.Is(err, usecase.ErrInvalidFilter) {
			t.Errorf("List(%+v) = %v, want ErrInvalidFilter", f, err)
		}
	}

	boom := errors.New("db down")
	if _, _, err := usecase.NewAuditService(&fakeAuditLog{err: boom}).List(t.Context(), domain.AuditFilter{}); !errors.Is(err, boom) {
		t.Errorf("error not propagated: %v", err)
	}
}
