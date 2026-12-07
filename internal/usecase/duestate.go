package usecase

import (
	"context"
	"sync"
	"time"
)

// MemoryDueState is a DueState kept in memory: it is shared only within one
// process. It is meant for tests.
type MemoryDueState struct {
	mu      sync.Mutex
	checked time.Time
}

var _ DueState = (*MemoryDueState)(nil)

// NewMemoryDueState returns a MemoryDueState that never checked.
func NewMemoryDueState() *MemoryDueState {
	return &MemoryDueState{}
}

// DueChecked implements DueState.
func (s *MemoryDueState) DueChecked(context.Context) (time.Time, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.checked, !s.checked.IsZero(), nil
}

// SetDueChecked implements DueState.
func (s *MemoryDueState) SetDueChecked(_ context.Context, t time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.checked = t

	return nil
}
