package domain_test

import (
	"testing"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

func TestPatientPermissions(t *testing.T) {
	t.Parallel()
	for _, granted := range []string{domain.PermissionPatientsEdit, domain.PermissionPatientsArchiveView} {
		s := domain.NewPermissionSet(granted)
		if !s.Has(domain.PermissionPatientsView) {
			t.Errorf("%s does not imply %s", granted, domain.PermissionPatientsView)
		}
	}
	if s := domain.NewPermissionSet(domain.PermissionPatientsEdit); s.Has(domain.PermissionPatientsArchiveView) {
		t.Error("edit implies archive.view")
	}
	if s := domain.NewPermissionSet(domain.PermissionPatientsView); s.Has(domain.PermissionPatientsEdit) {
		t.Error("view implies edit")
	}
}

func TestPatientHidden(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	closed := func(ago time.Duration) *time.Time {
		at := now.Add(-ago)
		return &at
	}
	for _, tc := range []struct {
		name              string
		closedAt          *time.Time
		allClosed, hidden bool
	}{
		{"open mission", nil, false, false},
		{"closed recently", closed(23 * time.Hour), true, false},
		{"closed long ago", closed(25 * time.Hour), true, true},
	} {
		p := domain.Patient{ClosedAt: tc.closedAt}
		if p.AllMissionsClosed() != tc.allClosed || p.Hidden(now) != tc.hidden {
			t.Errorf("%s: AllMissionsClosed = %v, Hidden = %v", tc.name, p.AllMissionsClosed(), p.Hidden(now))
		}
	}
}
