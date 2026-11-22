package domain_test

import (
	"testing"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

func TestProviderLogoutRevokesToken(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC)
	bySubject := domain.ProviderLogout{Subject: "alice", IssuedAt: at}
	bySID := domain.ProviderLogout{SID: "s1", IssuedAt: at}
	byBoth := domain.ProviderLogout{Subject: "alice", SID: "s1", IssuedAt: at}

	tests := []struct {
		name     string
		logout   domain.ProviderLogout
		subject  string
		sid      string
		issuedAt time.Time
		want     bool
	}{
		{"subject, issued before", bySubject, "alice", "s9", at.Add(-time.Minute), true},
		{"subject, issued at the same time", bySubject, "alice", "", at, true},
		{"subject, issued after", bySubject, "alice", "", at.Add(time.Second), false},
		{"other subject", bySubject, "bob", "", at.Add(-time.Minute), false},
		{"subject, no iat", bySubject, "alice", "", time.Time{}, true},
		{"sid matches", bySID, "bob", "s1", at.Add(-time.Minute), true},
		{"other sid", bySID, "bob", "s2", at.Add(-time.Minute), false},
		{"sid logout, token without sid", bySID, "bob", "", at.Add(-time.Minute), false},
		{"both match", byBoth, "alice", "s1", at.Add(-time.Minute), true},
		{"both, other session of the subject", byBoth, "alice", "s2", at.Add(-time.Minute), false},
		{"both, same sid of another subject", byBoth, "bob", "s1", at.Add(-time.Minute), false},
		{"both, token without sid falls back to subject", byBoth, "alice", "", at.Add(-time.Minute), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.logout.RevokesToken(tt.subject, tt.sid, tt.issuedAt); got != tt.want {
				t.Errorf("RevokesToken(%q, %q, %v) = %t, want %t", tt.subject, tt.sid, tt.issuedAt, got, tt.want)
			}
		})
	}
}

func TestProviderLogoutRevokesSession(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC)
	l := domain.ProviderLogout{Subject: "alice", IssuedAt: at}

	tests := []struct {
		name    string
		started time.Time
		now     time.Time
		want    bool
	}{
		{"started before", at.Add(-time.Hour), at.Add(time.Hour), true},
		{"started within the clock skew", at.Add(time.Minute), at.Add(time.Hour), true},
		{"started after the clock skew", at.Add(3 * time.Minute), at.Add(time.Hour), false},
		{"future iat is capped at now", at.Add(-time.Second), at.Add(-time.Minute), false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := l.RevokesSession("alice", "", tt.started, tt.now); got != tt.want {
				t.Errorf("RevokesSession(started %v, now %v) = %t, want %t", tt.started, tt.now, got, tt.want)
			}
		})
	}
	if l.RevokesSession("bob", "", at.Add(-time.Hour), at) {
		t.Error("revokes a session of another subject")
	}
}
