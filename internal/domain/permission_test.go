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

	view := domain.NewPermissionSet(domain.PermissionMissionsHistoryView)
	if !view.Has(domain.PermissionMissionsHistorySearch) {
		t.Error("view does not imply search")
	}

	search := domain.NewPermissionSet(domain.PermissionMissionsHistorySearch)
	if search.Has(domain.PermissionMissionsHistoryView) {
		t.Error("search implies view")
	}

	details := domain.NewPermissionSet(domain.PermissionMissionsHistoryDetails)
	if !details.Has(domain.PermissionMissionsHistorySearch) || details.Has(domain.PermissionMissionsHistoryView) {
		t.Errorf("details = %v, want details and search", details.Names())
	}

	if search.Has(domain.PermissionMissionsHistoryDetails) {
		t.Error("search implies details")
	}

	if got := view.Names(); !slices.Equal(got, []string{domain.PermissionMissionsHistoryDetails, domain.PermissionMissionsHistorySearch, domain.PermissionMissionsHistoryView}) {
		t.Errorf("Names() = %v", got)
	}

	if got := domain.PermissionsFrom(context.Background()); got.Has(domain.PermissionMissionsHistorySearch) || got.Names() == nil {
		t.Errorf("empty context permissions %v", got.Names())
	}

	if !domain.PermissionsFrom(domain.WithPermissions(context.Background(), view)).Has(domain.PermissionMissionsHistoryView) {
		t.Error("WithPermissions lost the set")
	}

	if domain.IsGrantablePermission("admin") || !domain.IsGrantablePermission(domain.PermissionMissionsHistoryView) {
		t.Error("IsGrantablePermission")
	}
}

func TestMissionClosedLongAgo(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)

	at := func(status domain.MissionStatus, ago time.Duration) domain.Mission {
		m := domain.Mission{
			Status:    status,
			UpdatedAt: now.Add(-ago),
		}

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

	search, details, view := domain.PermissionWorkflowsView, domain.PermissionWorkflowsEdit, domain.PermissionWorkflowsManage
	for _, tc := range []struct {
		name   string
		owner  []string
		scopes []string
		want   []string
	}{
		{"no scopes", []string{view}, nil, []string{}},
		{"scope not held", []string{search}, []string{view}, []string{search}},
		{"held and scoped", []string{view}, []string{view}, []string{details, view, search}},
		{"details scope", []string{view}, []string{details}, []string{details, search}},
		{"requirement lost", []string{domain.PermissionMissionsHistoryView, domain.PermissionMissionsView}, []string{domain.PermissionMissionsHistoryView}, []string{}},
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

// The catalog's implications stay within a kind and have no cycles, and
// every name it refers to exists.
func TestGrantablePermissions_Consistent(t *testing.T) {
	t.Parallel()

	seen := map[string]bool{}
	for _, p := range domain.GrantablePermissions {
		if seen[p.Name] {
			t.Errorf("%s listed twice", p.Name)
		}

		seen[p.Name] = true
		if p.Area == "" || p.Description == "" || (p.Kind != domain.PermissionPersonal && p.Kind != domain.PermissionFunctional) {
			t.Errorf("%s: incomplete %+v", p.Name, p)
		}

		for _, i := range p.Implies {
			if !domain.IsPermissionOfKind(i, p.Kind) {
				t.Errorf("%s implies %s of another kind or unknown", p.Name, i)
			}
		}

		for _, r := range p.Requires {
			if !domain.IsGrantablePermission(r) {
				t.Errorf("%s requires unknown %s", p.Name, r)
			}
		}
	}

	var visit func(name string, path []string)

	visit = func(name string, path []string) {
		if slices.Contains(path, name) {
			t.Fatalf("implication cycle %v", append(path, name))
		}

		p, _ := domain.LookupPermission(name)
		for _, i := range p.Implies {
			visit(i, append(path, name))
		}
	}
	for _, p := range domain.GrantablePermissions {
		visit(p.Name, nil)
	}
}

func TestResolvePermissions(t *testing.T) {
	t.Parallel()
	// Names of the other kind are ignored, historic ones need the view.
	got := domain.ResolvePermissions(
		[]string{domain.PermissionMissionsHistoryView, domain.PermissionMissionsView, domain.PermissionAuditView},
		[]string{domain.PermissionMissionsEdit, domain.PermissionAuditView},
	).Names()

	want := []string{
		domain.PermissionAuditView, domain.PermissionMissionsEdit, domain.PermissionMissionsHistoryDetails,
		domain.PermissionMissionsHistorySearch, domain.PermissionMissionsHistoryView, domain.PermissionMissionsView,
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}

	if got := domain.ResolvePermissions([]string{domain.PermissionMissionsHistoryView}, nil).Names(); len(got) != 0 {
		t.Errorf("history without view: %v", got)
	}
}
