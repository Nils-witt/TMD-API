package usecase

import (
	"context"
	"errors"
	"fmt"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/slicesx"
)

// Audit log page sizes.
const (
	DefaultAuditLimit = 50
	MaxAuditLimit     = 200
)

// ErrInvalidFilter is returned for an audit filter with malformed values.
var ErrInvalidFilter = errors.New("invalid filter")

// AuditService reads the audit log.
type AuditService struct {
	log AuditLogRepository
}

// NewAuditService creates an AuditService.
func NewAuditService(log AuditLogRepository) *AuditService {
	return &AuditService{log: log}
}

// List returns a page of audit entries matching f, newest first. A zero
// f.Limit means DefaultAuditLimit; larger limits are capped at MaxAuditLimit.
// next is the cursor (Before) for the following page, empty on the last one.
// Malformed IDs or a negative limit yield an error wrapping ErrInvalidFilter.
func (s *AuditService) List(ctx context.Context, f domain.AuditFilter) (entries []domain.AuditEntry, next string, err error) {
	switch {
	case f.Limit < 0:
		return nil, "", fmt.Errorf("%w: negative limit", ErrInvalidFilter)
	case f.Limit == 0:
		f.Limit = DefaultAuditLimit
	case f.Limit > MaxAuditLimit:
		f.Limit = MaxAuditLimit
	}

	if f.EntityID != "" && !validID(f.EntityID) {
		return nil, "", fmt.Errorf("%w: entity_id is not a UUID", ErrInvalidFilter)
	}

	if f.Before != "" && !validID(f.Before) {
		return nil, "", fmt.Errorf("%w: before is not a UUID", ErrInvalidFilter)
	}

	// Fetch one extra entry to learn whether another page exists.
	want := f.Limit
	f.Limit++

	entries, err = s.log.List(ctx, f)
	if err != nil {
		return nil, "", fmt.Errorf("listing audit log: %w", err)
	}

	if len(entries) > want {
		entries = entries[:want]
		next = entries[want-1].ID
	}

	entries = slicesx.NonNil(entries)

	return entries, next, nil
}
