package rediscluster

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// Inbox stream defaults.
const (
	// inboxStreamGroup is the consumer group of the workers: each id goes
	// to one of them.
	inboxStreamGroup = "workers"
	// inboxStreamMaxLen bounds the stream, approximately: the ids are
	// acknowledged as they are read, the inbox table is what counts.
	inboxStreamMaxLen = 10000
	// inboxStreamCount is how many ids a worker reads at once.
	inboxStreamCount = 16
	// defaultInboxStreamBlock is how long a read waits for an id.
	defaultInboxStreamBlock = 5 * time.Second
)

// InboxStream implements usecase.InboxPublisher and usecase.InboxReceiver
// with a Redis stream read by a consumer group: each id published goes to
// one worker. An id lost on the way (Redis down, a worker gone) is found by
// the workers' scan of the inbox table.
type InboxStream struct {
	client *redis.Client
	key    string
	block  time.Duration
}

var (
	_ usecase.InboxPublisher = (*InboxStream)(nil)
	_ usecase.InboxReceiver  = (*InboxStream)(nil)
)

// NewInboxStream returns the inbox stream with its key starting with
// prefix.
func NewInboxStream(client *redis.Client, prefix string) *InboxStream {
	return &InboxStream{client: client, key: prefix + "worker-inbox", block: defaultInboxStreamBlock}
}

// SetBlock sets how long Receive waits for an id. It is meant for tests.
func (s *InboxStream) SetBlock(d time.Duration) { s.block = d }

// Publish implements usecase.InboxPublisher.
func (s *InboxStream) Publish(ctx context.Context, ids ...string) error {
	if len(ids) == 0 {
		return nil
	}

	_, err := s.client.Pipelined(ctx, func(p redis.Pipeliner) error {
		for _, id := range ids {
			p.XAdd(ctx, &redis.XAddArgs{
				Stream: s.key, MaxLen: inboxStreamMaxLen, Approx: true, Values: []any{"id", id},
			})
		}

		return nil
	})
	if err != nil {
		return fmt.Errorf("redis: publishing inbox rows: %w", err)
	}

	return nil
}

// Receive implements usecase.InboxReceiver. The ids read are acknowledged
// at once: the inbox table, not the stream, tells whether a row is handled.
func (s *InboxStream) Receive(ctx context.Context, consumer string) ([]string, error) {
	streams, err := s.read(ctx, consumer)
	if isRedisErr(err, "NOGROUP") {
		if err := s.createGroup(ctx); err != nil {
			return nil, err
		}

		streams, err = s.read(ctx, consumer)
	}

	if errors.Is(err, redis.Nil) {
		return nil, nil
	}

	if err != nil {
		return nil, err
	}

	var ids, msgs []string

	for _, st := range streams {
		for _, m := range st.Messages {
			msgs = append(msgs, m.ID)
			if id, ok := m.Values["id"].(string); ok && id != "" {
				ids = append(ids, id)
			}
		}
	}

	if len(msgs) > 0 {
		if err := s.client.XAck(ctx, s.key, inboxStreamGroup, msgs...).Err(); err != nil {
			return ids, fmt.Errorf("redis: acknowledging inbox rows: %w", err)
		}
	}

	return ids, nil
}

// Leave removes consumer from the group, when its worker stops.
func (s *InboxStream) Leave(ctx context.Context, consumer string) error {
	err := s.client.XGroupDelConsumer(ctx, s.key, inboxStreamGroup, consumer).Err()
	// Without the stream or its group there is nothing to leave.
	if err != nil && !isRedisErr(err, "NOGROUP") && s.client.Exists(ctx, s.key).Val() != 0 {
		return fmt.Errorf("redis: leaving the inbox stream: %w", err)
	}

	return nil
}

// read reads the ids published since the group last read, as consumer;
// redis.Nil (wrapped) if none came within the block time.
func (s *InboxStream) read(ctx context.Context, consumer string) ([]redis.XStream, error) {
	streams, err := s.client.XReadGroup(ctx, &redis.XReadGroupArgs{
		Group: inboxStreamGroup, Consumer: consumer, Streams: []string{s.key, ">"},
		Count: inboxStreamCount, Block: s.block,
	}).Result()
	if err != nil {
		return nil, fmt.Errorf("redis: reading inbox rows: %w", err)
	}

	return streams, nil
}

// isRedisErr reports whether err is the Redis error reply of kind
// (its first word, e.g. NOGROUP).
func isRedisErr(err error, kind string) bool {
	var re redis.Error
	return errors.As(err, &re) && strings.HasPrefix(re.Error(), kind)
}

// createGroup creates the stream and its consumer group, reading the ids
// in the stream already too: those published before the first worker
// started. An id of a row handled since is skipped by the claim.
func (s *InboxStream) createGroup(ctx context.Context) error {
	err := s.client.XGroupCreateMkStream(ctx, s.key, inboxStreamGroup, "0").Err()
	if err != nil && !isRedisErr(err, "BUSYGROUP") {
		return fmt.Errorf("redis: creating the inbox consumer group: %w", err)
	}

	return nil
}
