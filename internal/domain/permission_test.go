package domain_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

func TestPermissionSet(t *testing.T) {
	t.Parallel()
	view := domain.NewPermissionSet(domain.PermissionMissionsClosedView)
	if !view.Has(domain.PermissionMissionsClosedSearch) {
		t.Error("view does not imply search")
	}
	search := domain.NewPermissionSet(domain.PermissionMissionsClosedSearch)
	if search.Has(domain.PermissionMissionsClosedView) {
		t.Error("search implies view")
	}
	details := domain.NewPermissionSet(domain.PermissionMissionsClosedDetails)
	if !details.Has(domain.PermissionMissionsClosedSearch) || details.Has(domain.PermissionMissionsClosedView) {
		t.Errorf("details = %v, want details and search", details.Names())
	}
	if search.Has(domain.PermissionMissionsClosedDetails) {
		t.Error("search implies details")
	}
	if got := view.Names(); !slices.Equal(got, []string{domain.PermissionMissionsClosedDetails, domain.PermissionMissionsClosedSearch, domain.PermissionMissionsClosedView}) {
		t.Errorf("Names() = %v", got)
	}
	if got := domain.PermissionsFrom(context.Background()); got.Has(domain.PermissionMissionsClosedSearch) || got.Names() == nil {
		t.Errorf("empty context permissions %v", got.Names())
	}
	if !domain.PermissionsFrom(domain.WithPermissions(context.Background(), view)).Has(domain.PermissionMissionsClosedView) {
		t.Error("WithPermissions lost the set")
	}
	if domain.IsGrantablePermission("admin") || !domain.IsGrantablePermission(domain.PermissionMissionsClosedView) {
		t.Error("IsGrantablePermission")
	}
}

func TestMissionClosedLongAgo(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	at := func(status domain.MissionStatus, ago time.Duration) domain.Mission {
		m := domain.Mission{Status: status}
		m.UpdatedAt = now.Add(-ago)
		return m
	}
	for _, tc := range []struct {
		m    domain.Mission
		want bool
	}{
		{at(domain.MissionClosed, 25*time.Hour), true},
		{at(domain.MissionClosed, 23*time.Hour), false},
		{at(domain.MissionDone, 72*time.Hour), false},
	} {
		if got := tc.m.ClosedLongAgo(now); got != tc.want {
			t.Errorf("%s updated %v ago: ClosedLongAgo = %v", tc.m.Status, now.Sub(tc.m.UpdatedAt), got)
		}
	}
}

func TestPermissionSet_Intersect(t *testing.T) {
	t.Parallel()
	search, details, view := domain.PermissionMissionsClosedSearch, domain.PermissionMissionsClosedDetails, domain.PermissionMissionsClosedView
	for _, tc := range []struct {
		name   string
		owner  []string
		scopes []string
		want   []string
	}{
		{"no scopes", []string{view}, nil, []string{}},
		{"scope not held", []string{search}, []string{view}, []string{search}},
		{"held and scoped", []string{view}, []string{view}, []string{details, search, view}},
		{"details scope", []string{view}, []string{details}, []string{details, search}},
		{"details not held", []string{search}, []string{details}, []string{search}},
		{"view scope implies search", []string{view}, []string{search}, []string{search}},
		{"owner without permissions", nil, []string{search, view}, []string{}},
		{"unknown scope", []string{view}, []string{"admin"}, []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := domain.NewPermissionSet(tc.owner...).Intersect(tc.scopes).Names()
			if !slices.Equal(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestMCPToken_Expired(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	past, future := now.Add(-time.Second), now.Add(time.Second)
	if (domain.MCPToken{}).Expired(now) {
		t.Error("a token without expiry expired")
	}
	if !(domain.MCPToken{ExpiresAt: &past}).Expired(now) || !(domain.MCPToken{ExpiresAt: &now}).Expired(now) {
		t.Error("a token at or past its expiry is valid")
	}
	if (domain.MCPToken{ExpiresAt: &future}).Expired(now) {
		t.Error("a token before its expiry expired")
	}
}
