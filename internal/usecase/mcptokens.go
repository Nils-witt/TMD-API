package usecase

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

const (
	// maxMCPTokenName bounds a token's name.
	maxMCPTokenName = 200
	// mcpTokenSecretBytes is the entropy of a token's secret.
	mcpTokenSecretBytes = 32
	// mcpTokenUsageInterval is how often last_used_at is updated at most.
	mcpTokenUsageInterval = 5 * time.Minute
)

// MCPTokenRepository persists the static MCP tokens with the hashes of their
// secrets. Get, List and ByHash see active (not revoked) tokens only; a
// missing one is domain.ErrNotFound.
type MCPTokenRepository interface {
	// Create stores t for the user t.Username with the secret's hash.
	Create(ctx context.Context, t domain.MCPToken, hash []byte) (domain.MCPToken, error)
	Get(ctx context.Context, id string) (domain.MCPToken, error)
	// List returns the tokens of username ("" for every user), newest first.
	List(ctx context.Context, username string) ([]domain.MCPToken, error)
	// Revoke soft-deletes the token with the UUID id.
	Revoke(ctx context.Context, id string) error
	ByHash(ctx context.Context, hash []byte) (domain.MCPToken, error)
	// TouchUsed sets the token's last use to now unless it was set less
	// than every ago.
	TouchUsed(ctx context.Context, id string, now time.Time, every time.Duration) error
}

// UsernameAuthenticator authenticates a known, enabled user by username
// (AuthService.AuthenticateUsername).
type UsernameAuthenticator interface {
	AuthenticateUsername(ctx context.Context, username string) (domain.Principal, error)
}

// SessionChoiceChecker validates the user function and scope a user works
// as (IdentityService.CheckChoice).
type SessionChoiceChecker interface {
	CheckChoice(ctx context.Context, p domain.Principal, c SessionChoice) (domain.Session, error)
}

// MCPTokenService manages the static MCP tokens and authenticates requests
// carrying one.
type MCPTokenService struct {
	repo    MCPTokenRepository
	users   UsernameAuthenticator
	choices SessionChoiceChecker
	now     func() time.Time
}

// MCPTokenSpec describes a token to issue.
type MCPTokenSpec struct {
	Name string
	// Scopes are grantable permissions; the token only ever gets those the
	// owner holds at the time of a request.
	Scopes []string
	// FunctionID is the user function the token works as, in the scope
	// ScopeID (empty for Global); empty for none.
	FunctionID string
	ScopeID    string
	ExpiresAt  *time.Time
}

// SetChoices makes the service check the user functions of new tokens with
// c; without it tokens cannot have one.
func (s *MCPTokenService) SetChoices(c SessionChoiceChecker) {
	s.choices = c
}

// NewMCPTokenService creates an MCPTokenService.
func NewMCPTokenService(repo MCPTokenRepository, users UsernameAuthenticator) *MCPTokenService {
	return &MCPTokenService{repo: repo, users: users, now: time.Now}
}

// Scopes returns the permissions a token may be scoped to.
func (s *MCPTokenService) Scopes() []domain.PermissionInfo {
	return slices.Clone(domain.GrantablePermissions)
}

// Create issues a token for owner and returns it with its secret, which is
// not stored and cannot be read again. The owner need not hold the scopes,
// but must be able to choose the user function (never the All permissions
// one).
func (s *MCPTokenService) Create(ctx context.Context, owner domain.Principal, spec MCPTokenSpec) (domain.MCPToken, string, error) {
	name, scopes, expiresAt := strings.TrimSpace(spec.Name), spec.Scopes, spec.ExpiresAt

	var functionID, scopeID string

	if spec.FunctionID != "" {
		if spec.FunctionID == domain.AllPermissionsFunctionID || s.choices == nil {
			return domain.MCPToken{}, "", fmt.Errorf("%w: an MCP token cannot work as user function %q", domain.ErrInvalid, spec.FunctionID)
		}

		sess, err := s.choices.CheckChoice(ctx, owner, SessionChoice{FunctionID: spec.FunctionID, ScopeID: spec.ScopeID})
		if err != nil {
			return domain.MCPToken{}, "", err
		}

		functionID, scopeID = sess.FunctionID, sess.ScopeID
	} else if spec.ScopeID != "" {
		return domain.MCPToken{}, "", fmt.Errorf("%w: a scope needs a user function", domain.ErrInvalid)
	}

	if err := checkNotBlank("name", name); err != nil {
		return domain.MCPToken{}, "", err
	}

	if err := checkMaxLen("name", name, maxMCPTokenName); err != nil {
		return domain.MCPToken{}, "", err
	}

	scopes, err := normalizeMCPScopes(scopes)
	if err != nil {
		return domain.MCPToken{}, "", err
	}

	if expiresAt != nil && !expiresAt.After(s.now()) {
		return domain.MCPToken{}, "", fmt.Errorf("%w: expires_at must be in the future", domain.ErrInvalid)
	}

	secret, err := newMCPTokenSecret()
	if err != nil {
		return domain.MCPToken{}, "", err
	}

	t, err := s.repo.Create(ctx, domain.MCPToken{
		Username: domain.NormalizeUsername(owner.Username), Name: name, Scopes: scopes, ExpiresAt: expiresAt,
		FunctionID: functionID, ScopeID: scopeID,
	}, hashMCPToken(secret))
	if err != nil {
		return domain.MCPToken{}, "", fmt.Errorf("creating MCP token: %w", err)
	}

	return t, secret, nil
}

// ListOwn returns the tokens of the user owner, newest first.
func (s *MCPTokenService) ListOwn(ctx context.Context, owner string) ([]domain.MCPToken, error) {
	return s.List(ctx, domain.NormalizeUsername(owner))
}

// GetOwn returns the token with the UUID id if the user owner owns it.
func (s *MCPTokenService) GetOwn(ctx context.Context, owner, id string) (domain.MCPToken, error) {
	t, err := s.Get(ctx, id)
	if err != nil {
		return domain.MCPToken{}, err
	}

	if t.Username != domain.NormalizeUsername(owner) {
		return domain.MCPToken{}, fmt.Errorf("%w: MCP token %q", domain.ErrNotFound, id)
	}

	return t, nil
}

// RevokeOwn revokes the token with the UUID id if the user owner owns it.
func (s *MCPTokenService) RevokeOwn(ctx context.Context, owner, id string) error {
	if _, err := s.GetOwn(ctx, owner, id); err != nil {
		return err
	}

	return s.Revoke(ctx, id)
}

// List returns the tokens of username, or of every user if it is empty,
// newest first.
func (s *MCPTokenService) List(ctx context.Context, username string) ([]domain.MCPToken, error) {
	list, err := s.repo.List(ctx, domain.NormalizeUsername(username))
	if err != nil {
		return nil, fmt.Errorf("listing MCP tokens: %w", err)
	}

	return list, nil
}

// Get returns any user's token with the UUID id.
func (s *MCPTokenService) Get(ctx context.Context, id string) (domain.MCPToken, error) {
	if err := requireID(id); err != nil {
		return domain.MCPToken{}, err
	}

	t, err := s.repo.Get(ctx, id)
	if err != nil {
		return domain.MCPToken{}, fmt.Errorf("loading MCP token: %w", err)
	}

	return t, nil
}

// Revoke revokes any user's token with the UUID id.
func (s *MCPTokenService) Revoke(ctx context.Context, id string) error {
	if err := requireID(id); err != nil {
		return err
	}

	if err := s.repo.Revoke(ctx, id); err != nil {
		return fmt.Errorf("revoking MCP token: %w", err)
	}

	return nil
}

// Authenticate returns the principal of the owner of the active, unexpired
// token raw, with Token set to limit its permissions. The owner must be a
// known, enabled user. Failures wrap domain.ErrUnauthenticated unless a
// backend failed.
func (s *MCPTokenService) Authenticate(ctx context.Context, raw string) (domain.Principal, error) {
	if !strings.HasPrefix(raw, domain.MCPTokenPrefix) {
		return domain.Principal{}, fmt.Errorf("%w: not an MCP token", domain.ErrUnauthenticated)
	}

	t, err := s.repo.ByHash(ctx, hashMCPToken(raw))
	if errors.Is(err, domain.ErrNotFound) {
		return domain.Principal{}, fmt.Errorf("%w: unknown or revoked MCP token", domain.ErrUnauthenticated)
	}

	if err != nil {
		return domain.Principal{}, fmt.Errorf("loading MCP token: %w", err)
	}

	now := s.now()
	if t.Expired(now) {
		return domain.Principal{}, fmt.Errorf("%w: MCP token %q has expired", domain.ErrUnauthenticated, t.ID)
	}

	p, err := s.users.AuthenticateUsername(ctx, t.Username)
	if err != nil {
		return domain.Principal{}, err
	}

	p.Token = &domain.TokenAuth{ID: t.ID, Scopes: slices.Clone(t.Scopes), FunctionID: t.FunctionID, ScopeID: t.ScopeID}
	if t.ExpiresAt != nil {
		p.ExpiresAt = *t.ExpiresAt
	}

	if err := s.repo.TouchUsed(ctx, t.ID, now, mcpTokenUsageInterval); err != nil {
		// The request may go ahead; only the usage record is stale.
		slog.WarnContext(ctx, "recording MCP token use failed", "token", t.ID, "error", err)
	}

	return p, nil
}

// normalizeMCPScopes checks that every scope is a grantable permission and
// returns them sorted without duplicates, never nil.
func normalizeMCPScopes(scopes []string) ([]string, error) {
	out := make([]string, 0, len(scopes))
	for _, sc := range scopes {
		if !domain.IsGrantablePermission(sc) {
			return nil, fmt.Errorf("%w: unknown scope %q", domain.ErrInvalid, sc)
		}

		out = append(out, sc)
	}

	slices.Sort(out)

	return slices.Compact(out), nil
}

func newMCPTokenSecret() (string, error) {
	b := make([]byte, mcpTokenSecretBytes)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generating MCP token: %w", err)
	}

	return domain.MCPTokenPrefix + base64.RawURLEncoding.EncodeToString(b), nil
}

func hashMCPToken(raw string) []byte {
	h := sha256.Sum256([]byte(raw))
	return h[:]
}
