package usecase

import (
	"context"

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
}

// NewIdentityService creates an IdentityService. An empty adminGroup grants
// the admin permission to no one, matching the closed admin endpoints.
func NewIdentityService(adminGroup string) *IdentityService {
	return &IdentityService{adminGroup: adminGroup}
}

// WhoAmI returns the profile and permissions of the authenticated caller.
func (s *IdentityService) WhoAmI(_ context.Context, p domain.Principal) Identity {
	if p.Groups == nil {
		p.Groups = []string{}
	}
	perms := []string{}
	if s.IsAdmin(p) {
		perms = append(perms, PermissionAdmin)
	}
	return Identity{Principal: p, Permissions: perms}
}

// IsAdmin reports whether p has the admin permission.
func (s *IdentityService) IsAdmin(p domain.Principal) bool {
	return s.adminGroup != "" && p.InGroup(s.adminGroup)
}
