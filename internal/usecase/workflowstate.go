package usecase

import (
	"context"
	"sync"
	"time"
)

// MemoryWorkflowState is a WorkflowEngineState kept in memory: it is shared
// only within one process. It is meant for tests.
type MemoryWorkflowState struct {
	now func() time.Time

	mu         sync.Mutex
	causes     map[string]memoryCause
	dueChecked time.Time
}

type memoryCause struct {
	depth   int
	expires time.Time
}

// NewMemoryWorkflowState returns an empty MemoryWorkflowState reading the time
// from now.
func NewMemoryWorkflowState(now func() time.Time) *MemoryWorkflowState {
	return &MemoryWorkflowState{now: now, causes: map[string]memoryCause{}}
}

// SetCause implements WorkflowEngineState.
func (s *MemoryWorkflowState) SetCause(_ context.Context, entity string, depth int, ttl time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	for k, c := range s.causes {
		if !now.Before(c.expires) {
			delete(s.causes, k)
		}
	}
	s.causes[entity] = memoryCause{depth: depth, expires: now.Add(ttl)}
	return nil
}

// Cause implements WorkflowEngineState.
func (s *MemoryWorkflowState) Cause(_ context.Context, entity string) (int, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.causes[entity]
	if !ok || !s.now().Before(c.expires) {
		return 0, false, nil
	}
	return c.depth, true, nil
}

// DueChecked implements WorkflowEngineState.
func (s *MemoryWorkflowState) DueChecked(context.Context) (time.Time, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dueChecked, !s.dueChecked.IsZero(), nil
}

// SetDueChecked implements WorkflowEngineState.
func (s *MemoryWorkflowState) SetDueChecked(_ context.Context, t time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dueChecked = t
	return nil
}
