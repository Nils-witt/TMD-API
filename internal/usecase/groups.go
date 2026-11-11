package usecase

import (
	"context"
	"fmt"
	"slices"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// GroupService answers questions about the stored directory groups.
type GroupService struct {
	groups GroupRepository
}

// NewGroupService creates a GroupService.
func NewGroupService(groups GroupRepository) *GroupService {
	return &GroupService{groups: groups}
}

// GroupViewer is the caller asking about groups: the admin group sees every
// group, everyone else only the groups named in Groups (group names as in
// domain.Principal.Groups).
type GroupViewer struct {
	IsAdmin bool
	Groups  []string
}

// Sees reports whether v may see g.
func (v GroupViewer) Sees(g domain.Group) bool {
	return v.IsAdmin || slices.Contains(v.Groups, g.Name)
}

// List returns the groups with at least one member that v sees, ordered by
// name.
func (s *GroupService) List(ctx context.Context, v GroupViewer) ([]domain.Group, error) {
	groups, err := s.groups.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing groups: %w", err)
	}
	groups = slices.DeleteFunc(groups, func(g domain.Group) bool { return !v.Sees(g) })
	if groups == nil {
		groups = []domain.Group{}
	}
	return groups, nil
}

// Members returns the group with the UUID id and its members. An id that is
// not a UUID, is unknown or names a group v does not see yields an error
// wrapping domain.ErrGroupNotFound.
func (s *GroupService) Members(ctx context.Context, v GroupViewer, id string) (domain.Group, []domain.User, error) {
	if !validID(id) {
		return domain.Group{}, nil, fmt.Errorf("%w: invalid id %q", domain.ErrGroupNotFound, id)
	}
	g, err := s.groups.Get(ctx, id)
	if err != nil {
		return domain.Group{}, nil, fmt.Errorf("loading group %q: %w", id, err)
	}
	if !v.Sees(g) {
		return domain.Group{}, nil, fmt.Errorf("%w: %q", domain.ErrGroupNotFound, id)
	}
	members, err := s.groups.Members(ctx, id)
	if err != nil {
		return domain.Group{}, nil, fmt.Errorf("listing members of group %q: %w", id, err)
	}
	if members == nil {
		members = []domain.User{}
	}
	return g, members, nil
}
