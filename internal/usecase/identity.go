package usecase

import (
	"context"
	"fmt"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// PermissionAdmin is granted to members of the admin group: it allows the
// admin endpoints and changing the catalogs.
const PermissionAdmin = "admin"

// Identity is the authenticated caller with what it may do, so that clients
// need not know the admin group's name.
type Identity struct {
	domain.Principal
	// Never nil, so it is encoded as [] rather than null.
	Permissions []string `json:"permissions"`
}

// IdentityService answers questions about the authenticated caller.
type IdentityService struct {
	adminGroup string
	grants     GroupPermissionRepository
}

// NewIdentityService creates an IdentityService. An empty adminGroup grants
// the admin permission to no one, matching the closed admin endpoints. grants
// holds the permissions admins granted to groups.
func NewIdentityService(adminGroup string, grants GroupPermissionRepository) *IdentityService {
	return &IdentityService{adminGroup: adminGroup, grants: grants}
}

// WhoAmI returns the profile and permissions of the authenticated caller:
// admin (if a member of the admin group) followed by the permissions of
// Permissions.
func (s *IdentityService) WhoAmI(ctx context.Context, p domain.Principal) (Identity, error) {
	if p.Groups == nil {
		p.Groups = []string{}
	}
	set, err := s.Permissions(ctx, p)
	if err != nil {
		return Identity{}, err
	}
	perms := []string{}
	if s.IsAdmin(p) {
		perms = append(perms, PermissionAdmin)
	}
	perms = append(perms, set.Names()...)
	return Identity{Principal: p, Permissions: perms}, nil
}

// Permissions returns the grantable permissions of p: all of them for the
// admin group, else those granted to p's groups, with the permissions they
// imply.
func (s *IdentityService) Permissions(ctx context.Context, p domain.Principal) (domain.PermissionSet, error) {
	if s.IsAdmin(p) {
		names := make([]string, 0, len(domain.GrantablePermissions))
		for _, g := range domain.GrantablePermissions {
			names = append(names, g.Name)
		}
		return domain.NewPermissionSet(names...), nil
	}
	if len(p.Groups) == 0 {
		return domain.NewPermissionSet(), nil
	}
	names, err := s.grants.ForGroupNames(ctx, p.Groups)
	if err != nil {
		return domain.PermissionSet{}, fmt.Errorf("loading permissions of %q: %w", p.Username, err)
	}
	return domain.NewPermissionSet(names...), nil
}

// IsAdmin reports whether p has the admin permission.
func (s *IdentityService) IsAdmin(p domain.Principal) bool {
	return s.adminGroup != "" && p.InGroup(s.adminGroup)
}
