package rediscluster_test

import (
	"slices"
	"testing"
	"time"

	"github.com/nils-witt/universal-go-api/internal/infrastructure/rediscluster"
)

func TestInboxStream(t *testing.T) {
	t.Parallel()
	client := newClient(t)
	ctx := t.Context()
	s := rediscluster.NewInboxStream(client, "t5:")
	s.SetBlock(100 * time.Millisecond)

	// The first read creates the group: nothing yet.
	if ids, err := s.Receive(ctx, "w1"); err != nil || len(ids) != 0 {
		t.Fatalf("first receive = %v, %v", ids, err)
	}

	if err := s.Publish(ctx, "a", "b", "c"); err != nil {
		t.Fatal(err)
	}

	if err := s.Publish(ctx); err != nil {
		t.Fatal(err)
	}
	// Each id goes to one consumer.
	var got []string

	for _, consumer := range []string{"w1", "w2", "w1"} {
		ids, err := s.Receive(ctx, consumer)
		if err != nil {
			t.Fatal(err)
		}

		got = append(got, ids...)
	}

	slices.Sort(got)

	if !slices.Equal(got, []string{"a", "b", "c"}) {
		t.Fatalf("received %v", got)
	}
	// Acknowledged: none is pending.
	pending, err := client.XPending(ctx, "t5:worker-inbox", "workers").Result()
	if err != nil || pending.Count != 0 {
		t.Fatalf("pending = %+v, %v", pending, err)
	}

	if err := s.Leave(ctx, "w2"); err != nil {
		t.Fatal(err)
	}

	// The stream deleted (e.g. Redis restarted) and an id published before
	// any worker reads: the group is made again and reads it.
	if err := client.Del(ctx, "t5:worker-inbox").Err(); err != nil {
		t.Fatal(err)
	}

	if err := s.Publish(ctx, "d"); err != nil {
		t.Fatal(err)
	}

	if ids, err := s.Receive(ctx, "w1"); err != nil || !slices.Equal(ids, []string{"d"}) {
		t.Fatalf("receive after the stream is made again = %v, %v", ids, err)
	}

	if ids, err := s.Receive(ctx, "w1"); err != nil || len(ids) != 0 {
		t.Fatalf("receive again = %v, %v", ids, err)
	}

	if err := rediscluster.NewInboxStream(client, "t6:").Leave(ctx, "w1"); err != nil {
		t.Fatalf("leaving a stream that does not exist: %v", err)
	}
}
