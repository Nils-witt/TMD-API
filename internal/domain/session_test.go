package domain_test

import (
	"context"
	"testing"

	"nilswitt.dev/tmd-api/internal/domain"
)

const (
	scopeParent = "0190a000-0000-7000-8000-000000000001"
	scopeChild  = "0190a000-0000-7000-8000-000000000002"
	scopeOther  = "0190a000-0000-7000-8000-000000000003"
)

func sessionIn(scope string, sub ...string) *domain.Session {
	return &domain.Session{ID: "s", ScopeID: scope, SubScopeIDs: sub}
}

// contextOf is a context with the session s, or without one for nil.
func contextOf(s *domain.Session) context.Context {
	if s == nil {
		return context.Background()
	}

	return domain.WithSession(context.Background(), *s)
}

func TestInScope(t *testing.T) {
	t.Parallel()

	parent := sessionIn(scopeParent, scopeChild)
	global := sessionIn("")

	tests := []struct {
		name      string
		sess      *domain.Session
		scope     string
		in, inOwn bool
	}{
		{"no session", nil, scopeOther, true, true},
		{"own scope", parent, scopeParent, true, true},
		{"sub scope", parent, scopeChild, true, false},
		{"other scope", parent, scopeOther, false, false},
		{"Global from a scope", parent, "", false, false},
		{"Global session", global, "", true, true},
		{"scope from Global", global, scopeParent, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := domain.InScope(contextOf(tt.sess), tt.scope); got != tt.in {
				t.Errorf("InScope = %v, want %v", got, tt.in)
			}

			if got := domain.InOwnScope(contextOf(tt.sess), tt.scope); got != tt.inOwn {
				t.Errorf("InOwnScope = %v, want %v", got, tt.inOwn)
			}
		})
	}
}

func TestNarrowScopeFilter(t *testing.T) {
	t.Parallel()

	parent := sessionIn(scopeParent, scopeChild)
	global := sessionIn("")

	tests := []struct {
		name      string
		sess      *domain.Session
		requested string
		want      string
		ok        bool
	}{
		{"unrestricted, no filter", nil, "", "", true},
		{"unrestricted, any scope", nil, "GLOBAL", domain.MissionScopeGlobal, true},
		{"own scope by default", parent, "", scopeParent, true},
		{"own scope", parent, scopeParent, scopeParent, true},
		{"sub scope", parent, scopeChild, scopeChild, true},
		{"other scope", parent, scopeOther, scopeOther, false},
		{"Global from a scope", parent, domain.MissionScopeGlobal, "", false},
		{"Global session by default", global, "", domain.MissionScopeGlobal, true},
		{"Global session asks Global", global, "Global", domain.MissionScopeGlobal, true},
		{"Global session asks a scope", global, scopeParent, scopeParent, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got, ok := domain.NarrowScopeFilter(contextOf(tt.sess), tt.requested)
			if ok != tt.ok || (ok && got != tt.want) {
				t.Errorf("NarrowScopeFilter(%q) = %q, %v; want %q, %v", tt.requested, got, ok, tt.want, tt.ok)
			}
		})
	}
}
