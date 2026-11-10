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
	if got := view.Names(); !slices.Equal(got, []string{domain.PermissionMissionsClosedSearch, domain.PermissionMissionsClosedView}) {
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
