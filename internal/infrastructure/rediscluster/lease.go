package rediscluster

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"

	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// renewScript extends the lease KEYS[1] by ARGV[2] ms if it is still held
// with the token ARGV[1].
var renewScript = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
  return redis.call("PEXPIRE", KEYS[1], ARGV[2])
end
return 0`)

// releaseScript deletes the lease KEYS[1] if it is still held with the token
// ARGV[1].
var releaseScript = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
  return redis.call("DEL", KEYS[1])
end
return 0`)

// LeaseManager implements usecase.LeaseManager with one Redis key per lease,
// holding the token of its holder and expiring after the lease TTL unless the
// holder renews it.
type LeaseManager struct {
	client   *redis.Client
	prefix   string
	instance string
	ttl      time.Duration
}

var _ usecase.LeaseManager = (*LeaseManager)(nil)

// NewLeaseManager returns a LeaseManager for the instance instance, its keys
// starting with prefix. A lease not renewed for ttl expires: an instance that
// stops is replaced within ttl.
func NewLeaseManager(client *redis.Client, prefix, instance string, ttl time.Duration) *LeaseManager {
	return &LeaseManager{client: client, prefix: prefix, instance: instance, ttl: ttl}
}

func (m *LeaseManager) key(name string) string { return m.prefix + "lease:" + name }

// TryAcquire implements usecase.LeaseManager. The lease is renewed every
// third of its TTL until released or lost.
func (m *LeaseManager) TryAcquire(ctx context.Context, name string) (usecase.Lease, bool, error) {
	token := m.instance + "/" + uuid.NewString()
	key := m.key(name)

	ok, err := m.client.SetNX(ctx, key, token, m.ttl).Result()
	if err != nil {
		return nil, false, fmt.Errorf("redis: acquiring lease %s: %w", name, err)
	}

	if !ok {
		return nil, false, nil
	}

	l := &lease{
		client: m.client, key: key, token: token, ttl: m.ttl,
		lost: make(chan struct{}), stop: make(chan struct{}), done: make(chan struct{}),
	}
	// The lease outlives the call: it is renewed until released or lost.
	go l.renew(context.WithoutCancel(ctx))

	return l, true, nil
}

// LeaseHolders implements usecase.LeaseManager.
func (m *LeaseManager) LeaseHolders(ctx context.Context) (map[string]string, error) {
	prefix := m.key("")

	keys, err := scanKeys(ctx, m.client, prefix+"*")
	if err != nil {
		return nil, err
	}

	holders := make(map[string]string, len(keys))
	for _, k := range keys {
		token, err := m.client.Get(ctx, k).Result()
		if errors.Is(err, redis.Nil) {
			continue // expired meanwhile
		}

		if err != nil {
			return nil, fmt.Errorf("redis: reading lease %s: %w", k, err)
		}

		holder := token
		if before, _, ok := strings.CutLast(token, "/"); ok {
			holder = before
		}

		holders[strings.TrimPrefix(k, prefix)] = holder
	}

	return holders, nil
}

// lease is a held lease, renewed by its own goroutine.
type lease struct {
	client *redis.Client
	key    string
	token  string
	ttl    time.Duration

	lost     chan struct{}
	lostOnce sync.Once
	stop     chan struct{}
	stopOnce sync.Once
	done     chan struct{}
}

func (l *lease) Lost() <-chan struct{} { return l.lost }

// renew extends the lease every third of its TTL. It gives the lease up as
// lost once another instance holds it, or when it could not be renewed for
// two thirds of its TTL, before it would expire.
func (l *lease) renew(ctx context.Context) {
	defer close(l.done)

	interval := l.ttl / 3

	t := time.NewTicker(interval)
	defer t.Stop()

	renewed := time.Now()

	for {
		select {
		case <-l.stop:
			return
		case <-t.C:
		}

		renewCtx, cancel := context.WithTimeout(ctx, interval)
		n, err := renewScript.Run(renewCtx, l.client, []string{l.key}, l.token, l.ttl.Milliseconds()).Int()

		cancel()

		switch {
		case err == nil && n == 1:
			renewed = time.Now()
		case err == nil || time.Since(renewed) >= l.ttl-interval:
			l.lostOnce.Do(func() { close(l.lost) })
			return
		}
	}
}

// Release stops renewing the lease and deletes it if it is still held.
func (l *lease) Release(ctx context.Context) error {
	l.stopOnce.Do(func() { close(l.stop) })
	<-l.done

	if err := releaseScript.Run(ctx, l.client, []string{l.key}, l.token).Err(); err != nil {
		return fmt.Errorf("redis: releasing lease: %w", err)
	}

	return nil
}
