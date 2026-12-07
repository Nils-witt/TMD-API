package usecase

import (
	"context"
	"fmt"
	"slices"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/slicesx"
)

// GroupService answers questions about the stored directory groups.
type GroupService struct {
	groups GroupRepository
}

// NewGroupService creates a GroupService.
func NewGroupService(groups GroupRepository) *GroupService {
	return &GroupService{groups: groups}
}

// seesGroup reports whether the caller of ctx may see g: the admin group sees
// every group, everyone else only their own.
func seesGroup(ctx context.Context, g domain.Group) bool {
	c := domain.CallerFrom(ctx)
	return c.Admin || slices.Contains(c.Groups, g.Name)
}

// List returns the groups with at least one member that the caller sees,
// ordered by name.
func (s *GroupService) List(ctx context.Context) ([]domain.Group, error) {
	groups, err := s.groups.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing groups: %w", err)
	}

	groups = slices.DeleteFunc(groups, func(g domain.Group) bool { return !seesGroup(ctx, g) })
	groups = slicesx.NonNil(groups)

	return groups, nil
}

// Members returns the group with the UUID id and its members. An id that is
// not a UUID, is unknown or names a group the caller does not see yields an error
// wrapping domain.ErrGroupNotFound.
func (s *GroupService) Members(ctx context.Context, id string) (domain.Group, []domain.User, error) {
	if !validID(id) {
		return domain.Group{}, nil, fmt.Errorf("%w: invalid id %q", domain.ErrGroupNotFound, id)
	}

	g, err := s.groups.Get(ctx, id)
	if err != nil {
		return domain.Group{}, nil, fmt.Errorf("loading group %q: %w", id, err)
	}

	if !seesGroup(ctx, g) {
		return domain.Group{}, nil, fmt.Errorf("%w: %q", domain.ErrGroupNotFound, id)
	}

	members, err := s.groups.Members(ctx, id)
	if err != nil {
		return domain.Group{}, nil, fmt.Errorf("listing members of group %q: %w", id, err)
	}

	members = slicesx.NonNil(members)

	return g, members, nil
}
