package usecase_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// memMCPTokens is an in-memory usecase.MCPTokenRepository.
type memMCPTokens struct {
	mu      sync.Mutex
	tokens  map[string]domain.MCPToken
	hashes  map[string][]byte
	revoked map[string]bool
	touched []string
	seq     int
}

func newMemMCPTokens() *memMCPTokens {
	return &memMCPTokens{tokens: map[string]domain.MCPToken{}, hashes: map[string][]byte{}, revoked: map[string]bool{}}
}

func (m *memMCPTokens) Create(_ context.Context, t domain.MCPToken, hash []byte) (domain.MCPToken, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	m.seq++
	t.ID = fmt.Sprintf("0196f3a0-0000-7000-8000-%012d", m.seq)
	m.tokens[t.ID] = t
	m.hashes[t.ID] = bytes.Clone(hash)

	return t, nil
}

func (m *memMCPTokens) Get(_ context.Context, id string) (domain.MCPToken, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	t, ok := m.tokens[id]
	if !ok || m.revoked[id] {
		return domain.MCPToken{}, domain.ErrNotFound
	}

	return t, nil
}

func (m *memMCPTokens) List(_ context.Context, username string) ([]domain.MCPToken, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	var out []domain.MCPToken

	for id, t := range m.tokens {
		if !m.revoked[id] && (username == "" || t.Username == username) {
			out = append(out, t)
		}
	}

	return out, nil
}

func (m *memMCPTokens) Revoke(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if _, ok := m.tokens[id]; !ok || m.revoked[id] {
		return domain.ErrNotFound
	}

	m.revoked[id] = true

	return nil
}

func (m *memMCPTokens) ByHash(_ context.Context, hash []byte) (domain.MCPToken, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	for id, h := range m.hashes {
		if bytes.Equal(h, hash) && !m.revoked[id] {
			return m.tokens[id], nil
		}
	}

	return domain.MCPToken{}, domain.ErrNotFound
}

func (m *memMCPTokens) TouchUsed(_ context.Context, id string, _ time.Time, every time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if every <= 0 {
		return errors.New("usage must be throttled")
	}

	m.touched = append(m.touched, id)

	return nil
}

func (m *memMCPTokens) expire(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	t := m.tokens[id]
	past := time.Now().Add(-time.Minute)
	t.ExpiresAt = &past
	m.tokens[id] = t
}

type fakeUsernameAuth struct {
	users map[string]domain.Principal
}

func (f fakeUsernameAuth) AuthenticateUsername(_ context.Context, username string) (domain.Principal, error) {
	p, ok := f.users[username]
	if !ok {
		return domain.Principal{}, fmt.Errorf("%w: user %q is disabled", domain.ErrUnauthenticated, username)
	}

	return p, nil
}

func newTokenService() (*usecase.MCPTokenService, *memMCPTokens) {
	repo := newMemMCPTokens()

	return usecase.NewMCPTokenService(repo, fakeUsernameAuth{users: map[string]domain.Principal{
		userAlice: {Subject: "uuid-a", Username: userAlice, Groups: []string{"ops"}},
	}}), repo
}

func TestMCPTokenService_Create(t *testing.T) {
	t.Parallel()

	future := time.Now().Add(time.Hour)

	past := time.Now().Add(-time.Hour)
	for _, tc := range []struct {
		name    string
		tokName string
		scopes  []string
		expires *time.Time
		wantErr string
	}{
		{name: "blank name", tokName: "  ", wantErr: "name must not be blank"},
		{name: "long name", tokName: strings.Repeat("x", 201), wantErr: "name is longer"},
		{name: "unknown scope", tokName: "a", scopes: []string{"admin"}, wantErr: `unknown scope "admin"`},
		{name: "past expiry", tokName: "a", expires: &past, wantErr: "expires_at must be in the future"},
		{name: "valid", tokName: " Claude ", scopes: []string{domain.PermissionMissionsHistoryView, domain.PermissionMissionsHistorySearch, domain.PermissionMissionsHistoryView}, expires: &future},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			s, _ := newTokenService()

			tok, secret, err := s.Create(t.Context(), domain.Principal{Username: "Alice"},
				usecase.MCPTokenSpec{Name: tc.tokName, Scopes: tc.scopes, ExpiresAt: tc.expires})
			if tc.wantErr != "" {
				if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("got %v, want %q", err, tc.wantErr)
				}

				return
			}

			if err != nil {
				t.Fatal(err)
			}

			if tok.Name != "Claude" || tok.Username != userAlice {
				t.Errorf("token %+v", tok)
			}

			if got := strings.Join(tok.Scopes, ","); got != "missions.history.search,missions.history.view" {
				t.Errorf("scopes %s", got)
			}
			// ugmcp_ + 32 bytes in unpadded base64url.
			if !strings.HasPrefix(secret, domain.MCPTokenPrefix) || len(secret) != len(domain.MCPTokenPrefix)+43 {
				t.Errorf("secret %q", secret)
			}
		})
	}
}

func TestMCPTokenService_Authenticate(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, repo := newTokenService()

	tok, secret, err := s.Create(ctx, domain.Principal{Username: userAlice}, usecase.MCPTokenSpec{Name: "a", Scopes: []string{domain.PermissionMissionsHistorySearch}})
	if err != nil {
		t.Fatal(err)
	}

	p, err := s.Authenticate(ctx, secret)
	if err != nil {
		t.Fatal(err)
	}

	if p.Username != userAlice || p.Token == nil || p.Token.ID != tok.ID || p.Token.Scopes[0] != domain.PermissionMissionsHistorySearch {
		t.Errorf("principal %+v", p)
	}

	if len(repo.touched) != 1 {
		t.Errorf("usage recorded %d times", len(repo.touched))
	}

	for name, raw := range map[string]string{
		"wrong secret": secret + "x",
		"no prefix":    strings.TrimPrefix(secret, domain.MCPTokenPrefix),
		"empty":        "",
	} {
		if _, err := s.Authenticate(ctx, raw); !errors.Is(err, domain.ErrUnauthenticated) {
			t.Errorf("%s: got %v", name, err)
		}
	}

	// The owner must still be a known, enabled user.
	_, bobSecret, err := s.Create(ctx, domain.Principal{Username: userBob}, usecase.MCPTokenSpec{Name: "b"})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := s.Authenticate(ctx, bobSecret); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Errorf("disabled owner: got %v", err)
	}

	repo.expire(tok.ID)

	if _, err := s.Authenticate(ctx, secret); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Errorf("expired: got %v", err)
	}

	_, secret2, err := s.Create(ctx, domain.Principal{Username: userAlice}, usecase.MCPTokenSpec{Name: "c"})
	if err != nil {
		t.Fatal(err)
	}

	p, err = s.Authenticate(ctx, secret2)
	if err != nil || p.Token == nil || len(p.Token.Scopes) != 0 {
		t.Fatalf("unscoped token: %+v %v", p, err)
	}

	if err := s.Revoke(ctx, p.Token.ID); err != nil {
		t.Fatal(err)
	}

	if _, err := s.Authenticate(ctx, secret2); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Errorf("revoked: got %v", err)
	}
}

func TestMCPTokenService_OwnerOnly(t *testing.T) {
	t.Parallel()
	ctx := t.Context()
	s, _ := newTokenService()

	tok, _, err := s.Create(ctx, domain.Principal{Username: userAlice}, usecase.MCPTokenSpec{Name: "a"})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := s.GetOwn(ctx, userBob, tok.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("GetOwn by another user: %v", err)
	}

	if err := s.RevokeOwn(ctx, userBob, tok.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("RevokeOwn by another user: %v", err)
	}

	if list, _ := s.ListOwn(ctx, userBob); len(list) != 0 {
		t.Errorf("bob lists %v", list)
	}

	if _, err := s.GetOwn(ctx, "ALICE", tok.ID); err != nil {
		t.Errorf("GetOwn by the owner: %v", err)
	}

	if list, _ := s.List(ctx, ""); len(list) != 1 {
		t.Errorf("admin lists %v", list)
	}

	if err := s.RevokeOwn(ctx, userAlice, tok.ID); err != nil {
		t.Fatal(err)
	}

	if _, err := s.Get(ctx, tok.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("revoked token: %v", err)
	}

	if _, err := s.Get(ctx, "not-a-uuid"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("malformed id: %v", err)
	}
}

func TestAuthenticateBearer_RejectsMCPTokens(t *testing.T) {
	t.Parallel()

	s := usecase.NewAuthService(fakeVerifier{p: domain.Principal{Username: userAlice}}, newFakeRepo(), &fakeDir{})
	if _, err := s.AuthenticateBearer(t.Context(), domain.MCPTokenPrefix+"x"); !errors.Is(err, domain.ErrUnauthenticated) {
		t.Errorf("got %v", err)
	}
}
