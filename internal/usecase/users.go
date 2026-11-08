package usecase

import (
	"context"
	"fmt"

	"github.com/nils-witt/universal-go-api/internal/domain"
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
	if users == nil {
		users = []domain.User{}
	}
	return users, nil
}

// Get returns the user with the directory id and its groups. An unknown id
// yields an error wrapping domain.ErrUserNotFound.
func (s *UserService) Get(ctx context.Context, id string) (domain.User, error) {
	u, err := s.users.GetByID(ctx, id)
	if err != nil {
		return domain.User{}, fmt.Errorf("loading user %q: %w", id, err)
	}
	return u, nil
}
