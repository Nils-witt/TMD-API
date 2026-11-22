package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/nils-witt/universal-go-api/internal/infrastructure/servicebus"
)

type fakeTokens struct {
	mu     sync.Mutex
	calls  int
	tokens []string
	err    error
	ttl    time.Duration
}

func (f *fakeTokens) RequestToken(_ context.Context, service string) (string, time.Time, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if service != unitsServiceName {
		return "", time.Time{}, errors.New("wrong service " + service)
	}
	f.calls++
	if f.err != nil {
		return "", time.Time{}, f.err
	}
	token := f.tokens[min(f.calls, len(f.tokens))-1]
	var expires time.Time
	if f.ttl > 0 {
		expires = time.Now().Add(f.ttl)
	}
	return token, expires, nil
}

func (f *fakeTokens) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

type fakeEndpoint struct {
	mu         sync.Mutex
	url, token string
}

func (f *fakeEndpoint) SetEndpoint(url, token string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.url, f.token = url, token
	return nil
}

func (f *fakeEndpoint) Endpoint() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.url
}

func (f *fakeEndpoint) get() (string, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.url, f.token
}

func unitsAnnouncement(url string) servicebus.Announcement {
	return servicebus.Announcement{Service: unitsServiceName, InstanceID: "u1", URL: url, IssuesTokens: true}
}

func testLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestUnitsWatcherIgnoresBadAnnouncements(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		a    servicebus.Announcement
	}{
		{"plain http without allow-http", unitsAnnouncement("http://units:8080")},
		{"no tokens issued", servicebus.Announcement{Service: unitsServiceName, URL: "https://units.example.com"}},
		{"not a URL", unitsAnnouncement("not a url")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			w := newUnitsWatcher(&fakeTokens{}, &fakeEndpoint{}, false, testLog())
			w.observe(tt.a)
			if url, due := w.due(); due || url != "" {
				t.Errorf("due() = %q, %v after %+v", url, due, tt.a)
			}
		})
	}
}

func TestUnitsWatcherDue(t *testing.T) {
	t.Parallel()
	client := &fakeEndpoint{}
	w := newUnitsWatcher(&fakeTokens{}, client, true, testLog())
	if _, due := w.due(); due {
		t.Fatal("due before any announcement")
	}
	w.observe(unitsAnnouncement("http://units:8080/"))
	if url, due := w.due(); !due || url != "http://units:8080" {
		t.Fatalf("due() = %q, %v; want the announced URL", url, due)
	}

	// Found, with a token: nothing to do.
	w.token = "tok_a"
	_ = client.SetEndpoint("http://units:8080", "tok_a")
	if _, due := w.due(); due {
		t.Error("due with a current token")
	}
	// A 401 for a token already replaced changes nothing.
	w.rejected("tok_old")
	if _, due := w.due(); due {
		t.Error("due after a 401 for a replaced token")
	}
	w.rejected("tok_a")
	if _, due := w.due(); !due {
		t.Error("not due after a 401 for the current token")
	}

	w.renew = false
	w.observe(unitsAnnouncement("http://units-2:8080"))
	if url, due := w.due(); !due || url != "http://units-2:8080" {
		t.Errorf("due() = %q, %v after the units server moved", url, due)
	}
}

func TestUnitsWatcherRun(t *testing.T) {
	t.Parallel()
	tokens := &fakeTokens{tokens: []string{"tok_1", "tok_2"}, ttl: time.Hour}
	client := &fakeEndpoint{}
	w := newUnitsWatcher(tokens, client, true, testLog())
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	go w.run(ctx)

	w.observe(unitsAnnouncement("http://units:8080"))
	waitFor(t, func() bool { _, token := client.get(); return token == "tok_1" })

	// Further announcements of the same server don't fetch a new token.
	w.observe(unitsAnnouncement("http://units:8080"))
	time.Sleep(50 * time.Millisecond)
	if n := tokens.callCount(); n != 1 {
		t.Fatalf("RequestToken called %d times, want 1", n)
	}

	// A 401 renews it (after minTokenRequestGap).
	w.rejected("tok_1")
	waitFor(t, func() bool { _, token := client.get(); return token == "tok_2" })
	if url, _ := client.get(); url != "http://units:8080" {
		t.Errorf("url = %q", url)
	}
}

func TestUnitsWatcherRunKeepsTryingAfterFailure(t *testing.T) {
	t.Parallel()
	tokens := &fakeTokens{err: servicebus.ErrNoReply}
	client := &fakeEndpoint{}
	w := newUnitsWatcher(tokens, client, true, testLog())
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	go w.run(ctx)

	w.observe(unitsAnnouncement("http://units:8080"))
	waitFor(t, func() bool { return tokens.callCount() == 1 })
	if url, token := client.get(); url != "" || token != "" {
		t.Errorf("endpoint set to %q, %q after a failed request", url, token)
	}
	if _, due := w.due(); !due {
		t.Error("not due any more after a failed request")
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met in time")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
