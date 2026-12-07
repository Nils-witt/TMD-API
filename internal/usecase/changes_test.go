package usecase_test

import (
	"slices"
	"testing"

	"github.com/nils-witt/universal-go-api/internal/usecase"
)

func TestChangeFeedCoalesces(t *testing.T) {
	t.Parallel()

	feed := usecase.NewChangeFeed()

	sub := feed.Subscribe()
	defer sub.Close()

	feed.Publish("tasks")
	feed.Publish("missions")
	feed.Publish("tasks")

	select {
	case <-sub.Ready():
	default:
		t.Fatal("Ready() not signalled after Publish")
	}

	types, resync := sub.Take()
	if resync || !slices.Equal(types, []string{"missions", "tasks"}) {
		t.Fatalf("Take() = %q, %v; want [missions tasks], false", types, resync)
	}

	if types, resync := sub.Take(); types != nil || resync {
		t.Fatalf("second Take() = %q, %v; want nothing pending", types, resync)
	}
}

func TestChangeFeedResync(t *testing.T) {
	t.Parallel()

	feed := usecase.NewChangeFeed()

	sub := feed.Subscribe()
	defer sub.Close()

	feed.Publish("missions")
	feed.Resync()

	if types, resync := sub.Take(); types != nil || !resync {
		t.Fatalf("Take() = %q, %v; want nil, true", types, resync)
	}
}

func TestChangeFeedClose(t *testing.T) {
	t.Parallel()

	feed := usecase.NewChangeFeed()
	sub := feed.Subscribe()
	sub.Close()

	feed.Publish("missions")

	select {
	case <-sub.Ready():
		t.Fatal("closed subscription signalled")
	default:
	}
}
