package usecase

import (
	"context"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// IdentityService answers questions about the authenticated caller.
type IdentityService struct{}

// NewIdentityService creates an IdentityService.
func NewIdentityService() *IdentityService {
	return &IdentityService{}
}

// WhoAmI returns the profile of the authenticated caller.
func (s *IdentityService) WhoAmI(_ context.Context, p domain.Principal) domain.Principal {
	if p.Groups == nil {
		p.Groups = []string{}
	}
	return p
}
