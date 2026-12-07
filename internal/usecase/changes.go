package usecase

import (
	"slices"
	"sync"
)

// ChangeFeed fans the entity types changed (table names such as "missions")
// out to its subscribers. Subscribers learn only which types changed, not
// which entities or how, so they reload what they show with their own
// permissions and nothing is revealed that a read would not reveal. It is
// safe for concurrent use.
type ChangeFeed struct {
	mu   sync.Mutex
	subs map[*ChangeSubscription]struct{}
}

// NewChangeFeed returns a feed without subscribers.
func NewChangeFeed() *ChangeFeed {
	return &ChangeFeed{subs: map[*ChangeSubscription]struct{}{}}
}

// ChangeSubscription collects the changes published since its last Take, so
// a slow subscriber coalesces them instead of blocking the feed.
type ChangeSubscription struct {
	feed    *ChangeFeed
	ready   chan struct{}
	mu      sync.Mutex
	pending map[string]struct{}
	resync  bool
}

// Subscribe starts collecting changes. Call Close when done.
func (f *ChangeFeed) Subscribe() *ChangeSubscription {
	s := &ChangeSubscription{feed: f, ready: make(chan struct{}, 1), pending: map[string]struct{}{}}
	f.mu.Lock()
	f.subs[s] = struct{}{}
	f.mu.Unlock()

	return s
}

// Publish records that entities of entityType changed.
func (f *ChangeFeed) Publish(entityType string) {
	f.each(func(s *ChangeSubscription) { s.pending[entityType] = struct{}{} })
}

// Resync tells every subscriber that changes may have been missed, such as
// while the database connection was lost, so everything must be reloaded.
func (f *ChangeFeed) Resync() {
	f.each(func(s *ChangeSubscription) { s.resync = true })
}

func (f *ChangeFeed) each(record func(*ChangeSubscription)) {
	f.mu.Lock()
	defer f.mu.Unlock()

	for s := range f.subs {
		s.mu.Lock()
		record(s)
		s.mu.Unlock()

		select {
		case s.ready <- struct{}{}:
		default: // already signalled, not taken yet
		}
	}
}

// Ready receives a value when changes are pending.
func (s *ChangeSubscription) Ready() <-chan struct{} {
	return s.ready
}

// Take returns and clears the pending changes: the sorted entity types, or
// resync if everything must be reloaded (then types is nil).
func (s *ChangeSubscription) Take() (types []string, resync bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	resync = s.resync
	if !resync {
		for t := range s.pending {
			types = append(types, t)
		}

		slices.Sort(types)
	}

	clear(s.pending)
	s.resync = false

	return types, resync
}

// Close ends the subscription.
func (s *ChangeSubscription) Close() {
	s.feed.mu.Lock()
	delete(s.feed.subs, s)
	s.feed.mu.Unlock()
}
