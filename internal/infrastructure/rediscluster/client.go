// Package rediscluster coordinates the instances of the API through Redis:
// leases for the jobs one instance at a time runs, a registry of the
// instances alive, the stream handing worker inbox rows to the workers, and
// the due task scanner's state.
package rediscluster

import (
	"context"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// pingTimeout bounds the connection check of Open.
const pingTimeout = 5 * time.Second

// Open connects to the Redis server at url (redis:// or rediss://) and
// verifies the connection.
func Open(ctx context.Context, url string) (*redis.Client, error) {
	opts, err := redis.ParseURL(url)
	if err != nil {
		return nil, fmt.Errorf("redis: parsing url: %w", err)
	}

	client := redis.NewClient(opts)

	pingCtx, cancel := context.WithTimeout(ctx, pingTimeout)
	defer cancel()

	if err := client.Ping(pingCtx).Err(); err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("redis: connecting: %w", err)
	}

	return client, nil
}

// scanBatchSize is the COUNT hint for each SCAN call.
const scanBatchSize = 100

// scanKeys returns every key matching pattern.
func scanKeys(ctx context.Context, client *redis.Client, pattern string) ([]string, error) {
	var keys []string

	iter := client.Scan(ctx, 0, pattern, scanBatchSize).Iterator()
	for key := range iter.Vals(ctx) {
		keys = append(keys, key)
	}

	if err := iter.Err(); err != nil {
		return nil, fmt.Errorf("redis: scanning %s: %w", pattern, err)
	}

	return keys, nil
}
