package usecase

import (
	"context"
	"fmt"
	"slices"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/slicesx"
)

// PermissionService lets admins grant personal permissions to groups and
// users.
type PermissionService struct {
	groups     GroupRepository
	grants     GroupPermissionRepository
	users      UserRepository
	userGrants UserPermissionRepository
}

// NewPermissionService creates a PermissionService.
func NewPermissionService(groups GroupRepository, grants GroupPermissionRepository, users UserRepository, userGrants UserPermissionRepository) *PermissionService {
	return &PermissionService{groups: groups, grants: grants, users: users, userGrants: userGrants}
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

	perms = slicesx.NonNil(perms)

	return perms, nil
}

// SetGroupPermissions makes perms, personal permissions, those of the group
// with the UUID id and returns them sorted. Unknown or functional
// permissions yield domain.ErrInvalid, an unknown group
// domain.ErrGroupNotFound.
func (s *PermissionService) SetGroupPermissions(ctx context.Context, id string, perms []string) ([]string, error) {
	perms, err := normalizePermissions(perms, domain.PermissionPersonal)
	if err != nil {
		return nil, err
	}

	if err := s.requireGroup(ctx, id); err != nil {
		return nil, err
	}

	if err := s.grants.ReplaceForGroup(ctx, id, perms); err != nil {
		return nil, fmt.Errorf("setting permissions of group %q: %w", id, err)
	}

	return perms, nil
}

// UserPermissions returns the permissions granted directly to the user with
// the UUID id, sorted and never nil. An unknown user yields
// domain.ErrUserNotFound.
func (s *PermissionService) UserPermissions(ctx context.Context, id string) ([]string, error) {
	if err := s.requireUser(ctx, id); err != nil {
		return nil, err
	}

	perms, err := s.userGrants.ForUser(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("loading permissions of user %q: %w", id, err)
	}

	perms = slicesx.NonNil(perms)

	return perms, nil
}

// SetUserPermissions makes perms, personal permissions, those granted
// directly to the user with the UUID id and returns them sorted.
func (s *PermissionService) SetUserPermissions(ctx context.Context, id string, perms []string) ([]string, error) {
	perms, err := normalizePermissions(perms, domain.PermissionPersonal)
	if err != nil {
		return nil, err
	}

	if err := s.requireUser(ctx, id); err != nil {
		return nil, err
	}

	if err := s.userGrants.ReplaceForUser(ctx, id, perms); err != nil {
		return nil, fmt.Errorf("setting permissions of user %q: %w", id, err)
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

func (s *PermissionService) requireUser(ctx context.Context, id string) error {
	if !validID(id) {
		return fmt.Errorf("%w: invalid id %q", domain.ErrUserNotFound, id)
	}

	if _, err := s.users.GetByID(ctx, id); err != nil {
		return fmt.Errorf("loading user %q: %w", id, err)
	}

	return nil
}
