package usecase

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"nilswitt.dev/tmd-api/internal/domain"
)

// AuthService authenticates callers and makes sure every authenticated caller
// is a known (LDAP-backed) user. Unknown users are looked up in the directory
// on their first login.
type AuthService struct {
	verifier TokenVerifier
	users    UserRepository
	dir      UserDirectory
	revoked  TokenRevocations
	// certificateEmails: see SetCertificateEmails.
	certificateEmails bool
}

// TokenRevocations tells which access tokens a sign-out at the provider
// revoked (NewTokenRevocations).
type TokenRevocations interface {
	Revoked(p domain.Principal) bool
}

// ProviderLogouts tells whether a sign-out at the provider revoked an access
// token of subject in the provider session sid, issued at issuedAt
// (*logout.Service of tmd-kit).
type ProviderLogouts interface {
	Revoked(subject, sid string, issuedAt time.Time) bool
}

// NewTokenRevocations returns the TokenRevocations of the provider logouts l.
func NewTokenRevocations(l ProviderLogouts) TokenRevocations {
	return logoutRevocations{logouts: l}
}

type logoutRevocations struct {
	logouts ProviderLogouts
}

// Revoked reports whether a logout revoked p's access token. Callers without
// one (proxy auth, MCP tokens) are never revoked by a logout.
func (r logoutRevocations) Revoked(p domain.Principal) bool {
	if p.Subject == "" || p.Claims == nil {
		return false
	}

	return r.logouts.Revoked(p.Subject, p.ProviderSID, p.IssuedAt)
}

// SetRevocations makes AuthenticateBearer refuse the access tokens r
// revoked.
func (s *AuthService) SetRevocations(r TokenRevocations) {
	s.revoked = r
}

// SetCertificateEmails makes AuthenticateCertificate take a certificate's
// common name for the user's email address rather than their username.
func (s *AuthService) SetCertificateEmails(on bool) {
	s.certificateEmails = on
}

// NewAuthService creates an AuthService.
func NewAuthService(verifier TokenVerifier, users UserRepository, dir UserDirectory) *AuthService {
	return &AuthService{verifier: verifier, users: users, dir: dir}
}

// AuthenticateBearer verifies an access token and requires its
// preferred_username to be a known, enabled user. The returned principal is
// derived from the token.
func (s *AuthService) AuthenticateBearer(ctx context.Context, rawToken string) (domain.Principal, error) {
	p, err := s.verifier.Verify(ctx, rawToken)
	if err != nil {
		return domain.Principal{}, err
	}

	if s.revoked != nil && s.revoked.Revoked(p) {
		return domain.Principal{}, fmt.Errorf("%w: the user signed out at the provider", domain.ErrUnauthenticated)
	}

	if p.Username == "" {
		return domain.Principal{}, fmt.Errorf("%w: token has no preferred_username", domain.ErrUnauthenticated)
	}

	if _, err := s.ensureUser(ctx, p.Username); err != nil {
		return domain.Principal{}, err
	}

	return p, nil
}

// AuthenticateCertificate authenticates a caller by the common name of the
// client certificate a trusted proxy verified: their username, or their email
// address (SetCertificateEmails). The returned principal is built from the
// stored user.
func (s *AuthService) AuthenticateCertificate(ctx context.Context, commonName string) (domain.Principal, error) {
	if commonName == "" {
		return domain.Principal{}, fmt.Errorf("%w: empty common name", domain.ErrUnauthenticated)
	}

	ensure := s.ensureUser
	if s.certificateEmails {
		ensure = s.ensureUserByEmail
	}

	u, err := ensure(ctx, commonName)
	if err != nil {
		return domain.Principal{}, err
	}

	return domain.Principal{
		Subject:  u.ID,
		Username: u.Username,
		Email:    u.Email,
		Name:     u.Name,
		Groups:   u.GroupNames(),
	}, nil
}

// AuthenticateSubject authenticates the owner of a static token: the user
// whose directory ID is sub, the OIDC subject (the IdP's sub is the LDAP
// entryUUID). Unlike a sign-in it never imports a user from the directory:
// a token's owner signed in to create it. Unknown and disabled users yield
// an error wrapping domain.ErrUnauthenticated.
func (s *AuthService) AuthenticateSubject(ctx context.Context, sub string) (domain.Principal, error) {
	if sub == "" {
		return domain.Principal{}, fmt.Errorf("%w: empty subject", domain.ErrUnauthenticated)
	}

	u, err := s.users.GetByDirectoryID(ctx, sub)
	if errors.Is(err, domain.ErrUserNotFound) {
		return domain.Principal{}, fmt.Errorf("%w: no user has the subject %q", domain.ErrUnauthenticated, sub)
	}

	if err != nil {
		return domain.Principal{}, fmt.Errorf("loading the user of subject %q: %w", sub, err)
	}

	if u.Disabled {
		return domain.Principal{}, fmt.Errorf("%w: user %q is disabled", domain.ErrUnauthenticated, u.Username)
	}

	return domain.Principal{
		Subject:  u.DirectoryID,
		Username: u.Username,
		Email:    u.Email,
		Name:     u.Name,
		Groups:   u.GroupNames(),
	}, nil
}

// ensureUser returns the enabled local user with username, importing it from
// the directory on first login. Usernames are matched case-insensitively.
// Unknown or disabled users yield an error wrapping domain.ErrUnauthenticated;
// infrastructure errors are returned wrapped.
func (s *AuthService) ensureUser(ctx context.Context, username string) (domain.User, error) {
	username = domain.NormalizeUsername(username)

	u, err := s.users.GetByUsername(ctx, username)
	switch {
	case err == nil:
		if u.Disabled {
			return domain.User{}, fmt.Errorf("%w: user %q is disabled", domain.ErrUnauthenticated, username)
		}

		return u, nil
	case !errors.Is(err, domain.ErrUserNotFound):
		return domain.User{}, fmt.Errorf("loading user %q: %w", username, err)
	}

	u, err = s.dir.FindByUsername(ctx, username)
	if err != nil {
		if errors.Is(err, domain.ErrUserNotFound) {
			return domain.User{}, fmt.Errorf("%w: user %q not in directory", domain.ErrUnauthenticated, username)
		}

		return domain.User{}, fmt.Errorf("directory lookup of %q: %w", username, err)
	}

	return s.importUser(ctx, u)
}

// ensureUserByEmail is ensureUser for the user with email. An address several
// users have names none of them.
func (s *AuthService) ensureUserByEmail(ctx context.Context, email string) (domain.User, error) {
	u, err := s.users.GetByEmail(ctx, email)
	switch {
	case err == nil:
		if u.Disabled {
			return domain.User{}, fmt.Errorf("%w: user %q is disabled", domain.ErrUnauthenticated, u.Username)
		}

		return u, nil
	case errors.Is(err, domain.ErrUserAmbiguous):
		return domain.User{}, fmt.Errorf("%w: %w", domain.ErrUnauthenticated, err)
	case !errors.Is(err, domain.ErrUserNotFound):
		return domain.User{}, fmt.Errorf("loading user with email %q: %w", email, err)
	}

	u, err = s.dir.FindByEmail(ctx, email)
	if errors.Is(err, domain.ErrUserNotFound) || errors.Is(err, domain.ErrUserAmbiguous) {
		return domain.User{}, fmt.Errorf("%w: email %q in directory: %w", domain.ErrUnauthenticated, email, err)
	}

	if err != nil {
		return domain.User{}, fmt.Errorf("directory lookup of email %q: %w", email, err)
	}

	// The directory also finds an entry by its further addresses, which are
	// not stored: the user would be imported again on every request.
	if !strings.EqualFold(u.Email, email) {
		return domain.User{}, fmt.Errorf("%w: %q is not the first email of user %q", domain.ErrUnauthenticated, email, u.Username)
	}

	return s.importUser(ctx, u)
}

// importUser stores the directory's user u on their first login.
func (s *AuthService) importUser(ctx context.Context, u domain.User) (domain.User, error) {
	u.Username = domain.NormalizeUsername(u.Username)
	// The import is attributed to the user logging in.
	id, err := s.users.Upsert(domain.WithActor(ctx, u.Username), u)
	if errors.Is(err, domain.ErrUserNotFound) {
		return domain.User{}, fmt.Errorf("%w: user %q is deleted", domain.ErrUnauthenticated, u.Username)
	}

	if err != nil {
		return domain.User{}, fmt.Errorf("storing user %q: %w", u.Username, err)
	}

	u.ID = id

	return u, nil
}
