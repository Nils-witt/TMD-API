package rediscluster

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// Registry implements usecase.InstanceRegistry with one expiring Redis key
// per instance, refreshed by its heartbeats.
type Registry struct {
	client *redis.Client
	prefix string
	ttl    time.Duration
}

var _ usecase.InstanceRegistry = (*Registry)(nil)

// NewRegistry returns a Registry with keys starting with prefix. An instance
// not heard of for ttl is forgotten.
func NewRegistry(client *redis.Client, prefix string, ttl time.Duration) *Registry {
	return &Registry{client: client, prefix: prefix + "instance:", ttl: ttl}
}

// Heartbeat implements usecase.InstanceRegistry.
func (r *Registry) Heartbeat(ctx context.Context, info usecase.InstanceInfo) error {
	b, err := json.Marshal(info)
	if err != nil {
		return fmt.Errorf("encoding instance info: %w", err)
	}

	if err := r.client.Set(ctx, r.prefix+info.ID, b, r.ttl).Err(); err != nil {
		return fmt.Errorf("redis: heartbeat: %w", err)
	}

	return nil
}

// Instances implements usecase.InstanceRegistry.
func (r *Registry) Instances(ctx context.Context) ([]usecase.InstanceInfo, error) {
	keys, err := scanKeys(ctx, r.client, r.prefix+"*")
	if err != nil || len(keys) == 0 {
		return nil, err
	}

	vals, err := r.client.MGet(ctx, keys...).Result()
	if err != nil && !errors.Is(err, redis.Nil) {
		return nil, fmt.Errorf("redis: reading instances: %w", err)
	}

	out := make([]usecase.InstanceInfo, 0, len(vals))
	for _, v := range vals {
		s, ok := v.(string)
		if !ok {
			continue // expired meanwhile
		}

		var info usecase.InstanceInfo
		if err := json.Unmarshal([]byte(s), &info); err != nil {
			return nil, fmt.Errorf("decoding instance info: %w", err)
		}

		out = append(out, info)
	}

	return out, nil
}
