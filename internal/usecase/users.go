package usecase

import (
	"context"
	"fmt"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/slicesx"
)

// UserService answers questions about the stored (LDAP-backed) users.
type UserService struct {
	users UserRepository
}

// NewUserService creates a UserService.
func NewUserService(users UserRepository) *UserService {
	return &UserService{users: users}
}

// List returns all users with their groups, ordered by username.
func (s *UserService) List(ctx context.Context) ([]domain.User, error) {
	users, err := s.users.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing users: %w", err)
	}

	users = slicesx.NonNil(users)

	return users, nil
}

// Get returns the user with the UUID id and its groups. An id that is not a
// UUID or is unknown yields an error wrapping domain.ErrUserNotFound.
func (s *UserService) Get(ctx context.Context, id string) (domain.User, error) {
	if !validID(id) {
		return domain.User{}, fmt.Errorf("%w: invalid id %q", domain.ErrUserNotFound, id)
	}

	u, err := s.users.GetByID(ctx, id)
	if err != nil {
		return domain.User{}, fmt.Errorf("loading user %q: %w", id, err)
	}

	return u, nil
}
