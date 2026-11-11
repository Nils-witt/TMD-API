package rediscluster

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// WorkflowState implements usecase.WorkflowEngineState in Redis.
type WorkflowState struct {
	client *redis.Client
	prefix string
}

var _ usecase.WorkflowEngineState = (*WorkflowState)(nil)

// NewWorkflowState returns a WorkflowState with keys starting with prefix.
func NewWorkflowState(client *redis.Client, prefix string) *WorkflowState {
	return &WorkflowState{client: client, prefix: prefix + "workflows:"}
}

// SetCause implements usecase.WorkflowEngineState.
func (s *WorkflowState) SetCause(ctx context.Context, entity string, depth int, ttl time.Duration) error {
	if err := s.client.Set(ctx, s.prefix+"cause:"+entity, depth, ttl).Err(); err != nil {
		return fmt.Errorf("redis: recording workflow cause: %w", err)
	}
	return nil
}

// Cause implements usecase.WorkflowEngineState.
func (s *WorkflowState) Cause(ctx context.Context, entity string) (int, bool, error) {
	depth, err := s.client.Get(ctx, s.prefix+"cause:"+entity).Int()
	if errors.Is(err, redis.Nil) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("redis: reading workflow cause: %w", err)
	}
	return depth, true, nil
}

// DueChecked implements usecase.WorkflowEngineState.
func (s *WorkflowState) DueChecked(ctx context.Context) (time.Time, bool, error) {
	v, err := s.client.Get(ctx, s.prefix+"due-checked").Result()
	if errors.Is(err, redis.Nil) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, fmt.Errorf("redis: reading workflow due time: %w", err)
	}
	t, err := time.Parse(time.RFC3339Nano, v)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("parsing workflow due time: %w", err)
	}
	return t, true, nil
}

// SetDueChecked implements usecase.WorkflowEngineState.
func (s *WorkflowState) SetDueChecked(ctx context.Context, t time.Time) error {
	if err := s.client.Set(ctx, s.prefix+"due-checked", t.UTC().Format(time.RFC3339Nano), 0).Err(); err != nil {
		return fmt.Errorf("redis: recording workflow due time: %w", err)
	}
	return nil
}
