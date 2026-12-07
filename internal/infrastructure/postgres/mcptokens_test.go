package postgres_test

import (
	"crypto/sha256"
	"errors"
	"testing"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/postgres"
)

func TestMCPTokenRepository(t *testing.T) {
	t.Parallel()
	pool := newPool(t)
	users := postgres.NewUserRepository(pool)
	repo := postgres.NewMCPTokenRepository(pool)
	audit := postgres.NewAuditLogRepository(pool)

	ctx := asActor(t, userAlice)
	if _, err := users.Upsert(asActor(t, "system"), domain.User{DirectoryID: "a", Username: userAlice}); err != nil {
		t.Fatal(err)
	}

	aliceID := must[domain.User](t)(users.GetByUsername(ctx, userAlice)).ID
	if _, err := users.Upsert(asActor(t, "system"), domain.User{DirectoryID: "b", Username: userBob}); err != nil {
		t.Fatal(err)
	}

	hash := func(s string) []byte { h := sha256.Sum256([]byte(s)); return h[:] }

	if _, err := repo.Create(t.Context(), domain.MCPToken{Username: userAlice, Name: "a"}, hash("x")); !errors.Is(err, domain.ErrNoActor) {
		t.Fatalf("create without actor: %v", err)
	}

	if _, err := repo.Create(ctx, domain.MCPToken{Username: "nobody", Name: "a"}, hash("x")); !errors.Is(err, domain.ErrInvalidReference) {
		t.Fatalf("unknown user: %v", err)
	}

	if _, err := repo.Create(ctx, domain.MCPToken{Username: userAlice, Name: " "}, hash("x")); !errors.Is(err, domain.ErrInvalid) {
		t.Fatalf("blank name: %v", err)
	}

	expires := time.Date(2999, 1, 2, 3, 4, 5, 678_000_000, time.UTC)

	tok := must[domain.MCPToken](t)(repo.Create(ctx, domain.MCPToken{
		Username: userAlice, Name: "Claude", Scopes: []string{domain.PermissionMissionsHistorySearch}, ExpiresAt: &expires,
	}, hash("one")))
	if !isUUIDv7(tok.ID) || tok.UserID != aliceID || tok.Username != userAlice || tok.CreatedBy != userAlice ||
		len(tok.Scopes) != 1 || !tok.ExpiresAt.Equal(expires) || tok.LastUsedAt != nil {
		t.Fatalf("created %+v", tok)
	}

	bobs := must[domain.MCPToken](t)(repo.Create(asActor(t, userBob), domain.MCPToken{Username: userBob, Name: "B"}, hash("two")))
	if bobs.Scopes == nil || bobs.ExpiresAt != nil {
		t.Errorf("bob's token %+v", bobs)
	}
	// Hashes are unique.
	if _, err := repo.Create(ctx, domain.MCPToken{Username: userAlice, Name: "dup"}, hash("one")); err == nil {
		t.Error("duplicate hash accepted")
	}

	if got := must[domain.MCPToken](t)(repo.ByHash(ctx, hash("one"))); got.ID != tok.ID {
		t.Errorf("by hash %+v", got)
	}

	if _, err := repo.ByHash(ctx, hash("none")); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("unknown hash: %v", err)
	}

	if list := must[[]domain.MCPToken](t)(repo.List(ctx, "")); len(list) != 2 || list[0].ID != bobs.ID {
		t.Errorf("list all %+v", list)
	}

	if list := must[[]domain.MCPToken](t)(repo.List(ctx, userAlice)); len(list) != 1 || list[0].ID != tok.ID {
		t.Errorf("list alice %+v", list)
	}

	// Usage is throttled and leaves no audit trace.
	now := time.Now().UTC().Truncate(time.Millisecond)
	if err := repo.TouchUsed(t.Context(), tok.ID, now, time.Minute); err != nil {
		t.Fatal(err)
	}

	if err := repo.TouchUsed(t.Context(), tok.ID, now.Add(30*time.Second), time.Minute); err != nil {
		t.Fatal(err)
	}

	got := must[domain.MCPToken](t)(repo.Get(ctx, tok.ID))
	if got.LastUsedAt == nil || !got.LastUsedAt.Equal(now) || !got.UpdatedAt.Equal(tok.UpdatedAt) {
		t.Errorf("after use %+v (last used %v)", got, got.LastUsedAt)
	}

	if err := repo.TouchUsed(t.Context(), tok.ID, now.Add(2*time.Minute), time.Minute); err != nil {
		t.Fatal(err)
	}

	if got := must[domain.MCPToken](t)(repo.Get(ctx, tok.ID)); !got.LastUsedAt.Equal(now.Add(2 * time.Minute)) {
		t.Errorf("after the interval: last used %v", got.LastUsedAt)
	}

	// Revoked tokens are gone; the revocation is audited under the actor.
	if err := repo.Revoke(asActor(t, userAdmin), tok.ID); err != nil {
		t.Fatal(err)
	}

	if err := repo.Revoke(ctx, tok.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("revoking twice: %v", err)
	}

	if _, err := repo.Get(ctx, tok.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("get revoked: %v", err)
	}

	if _, err := repo.ByHash(ctx, hash("one")); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("revoked by hash: %v", err)
	}

	entries := must[[]domain.AuditEntry](t)(audit.List(ctx, domain.AuditFilter{EntityType: "mcp_tokens", EntityID: tok.ID, Limit: 10}))
	// mcp_token_secrets has no audit trigger: neither the hash nor the
	// usage is ever recorded.
	if len(entries) != 2 || entries[0].Action != domain.AuditDelete || entries[0].Actor != userAdmin || entries[1].Action != domain.AuditCreate {
		t.Fatalf("audit %+v", entries)
	}

	for _, e := range entries {
		for k := range e.Changes {
			if k == "token_hash" || k == "last_used_at" {
				t.Errorf("audit records %s", k)
			}
		}
	}
}
