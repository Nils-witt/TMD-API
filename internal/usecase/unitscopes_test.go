package usecase_test

import (
	"context"
	"errors"
	"testing"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// scopedUnitScopes has u1 in scope a, u2 in scope b and u3 in Global.
type scopedUnitScopes struct{}

func (scopedUnitScopes) List(context.Context, domain.Page) ([]domain.UnitScope, error) {
	return []domain.UnitScope{{ID: "r1", UnitID: "u1", ScopeID: "a"}, {ID: "r2", UnitID: "u2", ScopeID: "b"}}, nil
}

func (scopedUnitScopes) Set(_ context.Context, unitID, scopeID string) (domain.UnitScope, error) {
	return domain.UnitScope{UnitID: unitID, ScopeID: scopeID}, nil
}

func (scopedUnitScopes) Clear(context.Context, string) error { return nil }

func (scopedUnitScopes) Scopes(context.Context) (map[string]string, error) {
	return map[string]string{"u1": "a", "u2": "b"}, nil
}

// knownUnits knows every unit.
type knownUnits struct{}

func (knownUnits) Unit(id string) (domain.Unit, bool) { return domain.Unit{ID: id}, true }

// inScope is the context of a session in scope (empty for Global) holding
// perms.
func inScope(scope string, perms ...string) context.Context {
	ctx := domain.WithSession(context.Background(), domain.Session{ScopeID: scope})
	return domain.WithPermissions(ctx, domain.NewPermissionSet(perms...))
}

// visibleUnits lists which of u1 to u3 a session in scope holding held may
// see asking for perm.
func visibleUnits(t *testing.T, scope, held, perm string) []string {
	t.Helper()

	visible, err := usecase.NewUnitScopeService(scopedUnitScopes{}, knownUnits{}).Visible(inScope(scope, held), perm)
	if err != nil {
		t.Fatalf("visible: %v", err)
	}

	var out []string

	for _, id := range []string{"u1", "u2", "u3"} {
		if visible(id) {
			out = append(out, id)
		}
	}

	return out
}

func TestUnitScopeService_Visible(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		scope string
		held  string
		perm  string
		units []string
	}{
		{"view in a scope", "a", domain.PermissionUnitsView, domain.PermissionUnitsView, []string{"u1"}},
		{"view in Global", "", domain.PermissionUnitsView, domain.PermissionUnitsView, []string{"u3"}},
		{"manage sees every unit", "a", domain.PermissionUnitsManage, domain.PermissionUnitsManage, []string{"u1", "u2", "u3"}},
		{"manage asking to view", "a", domain.PermissionUnitsManage, domain.PermissionUnitsView, []string{"u1"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := visibleUnits(t, tt.scope, tt.held, tt.perm)
			if len(got) != len(tt.units) {
				t.Fatalf("visible %v, want %v", got, tt.units)
			}

			for i := range got {
				if got[i] != tt.units[i] {
					t.Fatalf("visible %v, want %v", got, tt.units)
				}
			}
		})
	}

	_, err := usecase.NewUnitScopeService(scopedUnitScopes{}, knownUnits{}).
		Visible(inScope("a", domain.PermissionUnitsView), domain.PermissionUnitsManage)
	if !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("manage without it: %v, want ErrForbidden", err)
	}
}

func TestUnitScopeService_List(t *testing.T) {
	t.Parallel()

	svc := usecase.NewUnitScopeService(scopedUnitScopes{}, knownUnits{})

	list, _, err := svc.List(inScope("a", domain.PermissionUnitsManage), domain.Page{}, false)
	if err != nil || len(list) != 1 || list[0].UnitID != "u1" {
		t.Errorf("own scope: %+v %v", list, err)
	}

	list, _, err = svc.List(inScope("a", domain.PermissionUnitsManage), domain.Page{}, true)
	if err != nil || len(list) != 2 {
		t.Errorf("all: %+v %v", list, err)
	}

	if _, _, err := svc.List(inScope("a", domain.PermissionUnitsView), domain.Page{}, true); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("all without units.manage: %v, want ErrForbidden", err)
	}
}

func TestUnitScopeService_SetAnyScope(t *testing.T) {
	t.Parallel()

	svc := usecase.NewUnitScopeService(scopedUnitScopes{}, knownUnits{})
	b := "00000000-0000-4000-8000-00000000000b"

	// u2 is in scope b, outside the session's scope a.
	if _, err := svc.Set(inScope("a", domain.PermissionUnitsManage), "u2", b); err != nil {
		t.Errorf("moving a unit of another scope: %v", err)
	}

	if _, err := svc.Set(inScope("a", domain.PermissionUnitsView), "u1", ""); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("without units.manage: %v, want ErrForbidden", err)
	}
}
