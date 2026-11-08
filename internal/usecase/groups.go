package usecase

import (
	"context"
	"fmt"

	"github.com/nils-witt/universal-go-api/internal/dn"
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

// List returns all groups with at least one member, ordered by name.
func (s *GroupService) List(ctx context.Context) ([]domain.Group, error) {
	groups, err := s.groups.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing groups: %w", err)
	}
	if groups == nil {
		groups = []domain.Group{}
	}
	return groups, nil
}

// Members returns the group identified by groupDN and its members. groupDN
// may use any case or RFC 4514 formatting; it is normalised first. A DN that
// cannot be parsed or is unknown yields an error wrapping
// domain.ErrGroupNotFound.
func (s *GroupService) Members(ctx context.Context, groupDN string) (domain.Group, []domain.User, error) {
	id, err := dn.Normalize(groupDN)
	if err != nil {
		return domain.Group{}, nil, fmt.Errorf("%w: %q: %w", domain.ErrGroupNotFound, groupDN, err)
	}
	g, err := s.groups.Get(ctx, id)
	if err != nil {
		return domain.Group{}, nil, fmt.Errorf("loading group %q: %w", id, err)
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
