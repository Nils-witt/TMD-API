package usecase

import (
	"context"
	"fmt"
	"slices"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// PermissionService lets admins grant permissions to groups.
type PermissionService struct {
	groups GroupRepository
	grants GroupPermissionRepository
}

// NewPermissionService creates a PermissionService.
func NewPermissionService(groups GroupRepository, grants GroupPermissionRepository) *PermissionService {
	return &PermissionService{groups: groups, grants: grants}
}

// Catalog returns the grantable permissions.
func (s *PermissionService) Catalog() []domain.PermissionInfo {
	return slices.Clone(domain.GrantablePermissions)
}

// GroupPermissions returns the permissions granted to the group with the UUID
// id, sorted and never nil. An unknown group yields an error wrapping
// domain.ErrGroupNotFound.
func (s *PermissionService) GroupPermissions(ctx context.Context, id string) ([]string, error) {
	if err := s.requireGroup(ctx, id); err != nil {
		return nil, err
	}
	perms, err := s.grants.ForGroup(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("loading permissions of group %q: %w", id, err)
	}
	if perms == nil {
		perms = []string{}
	}
	return perms, nil
}

// SetGroupPermissions makes perms the permissions of the group with the UUID
// id and returns them sorted. Unknown permissions yield domain.ErrInvalid, an
// unknown group domain.ErrGroupNotFound.
func (s *PermissionService) SetGroupPermissions(ctx context.Context, id string, perms []string) ([]string, error) {
	perms = slices.Clone(perms)
	slices.Sort(perms)
	perms = slices.Compact(perms)
	for _, p := range perms {
		if !domain.IsGrantablePermission(p) {
			return nil, fmt.Errorf("%w: unknown permission %q", domain.ErrInvalid, p)
		}
	}
	if err := s.requireGroup(ctx, id); err != nil {
		return nil, err
	}
	if err := s.grants.ReplaceForGroup(ctx, id, perms); err != nil {
		return nil, fmt.Errorf("setting permissions of group %q: %w", id, err)
	}
	if perms == nil {
		perms = []string{}
	}
	return perms, nil
}

func (s *PermissionService) requireGroup(ctx context.Context, id string) error {
	if !validID(id) {
		return fmt.Errorf("%w: invalid id %q", domain.ErrGroupNotFound, id)
	}
	if _, err := s.groups.Get(ctx, id); err != nil {
		return fmt.Errorf("loading group %q: %w", id, err)
	}
	return nil
}
