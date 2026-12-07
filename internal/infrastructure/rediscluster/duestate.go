package rediscluster

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// DueState implements usecase.DueState in Redis.
type DueState struct {
	client *redis.Client
	key    string
}

var _ usecase.DueState = (*DueState)(nil)

// NewDueState returns a DueState kept under a key starting with prefix.
func NewDueState(client *redis.Client, prefix string) *DueState {
	return &DueState{client: client, key: prefix + "workflows:due-checked"}
}

// DueChecked implements usecase.DueState.
func (s *DueState) DueChecked(ctx context.Context) (time.Time, bool, error) {
	v, err := s.client.Get(ctx, s.key).Result()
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

// SetDueChecked implements usecase.DueState.
func (s *DueState) SetDueChecked(ctx context.Context, t time.Time) error {
	if err := s.client.Set(ctx, s.key, t.UTC().Format(time.RFC3339Nano), 0).Err(); err != nil {
		return fmt.Errorf("redis: recording workflow due time: %w", err)
	}

	return nil
}
