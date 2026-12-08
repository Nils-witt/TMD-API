package postgres_test

import (
	"errors"
	"log/slog"
	"testing"

	"nilswitt.dev/tmd-kit/tokens"
	"nilswitt.dev/tmd-kit/tokens/apitoken"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/infrastructure/postgres"
	"nilswitt.dev/tmd-api/internal/usecase"
)

func TestDisabledUserOutbox(t *testing.T) {
	t.Parallel()

	pool := newPool(t)
	ctx := domain.WithActor(t.Context(), domain.SystemActor)
	users := postgres.NewUserRepository(pool)
	outbox := postgres.NewDisabledUserOutbox(pool)

	pending := func() []domain.DisabledUserEvent {
		t.Helper()

		list, err := outbox.Pending(ctx)
		if err != nil {
			t.Fatal(err)
		}

		return list
	}

	aliceID, err := users.Upsert(ctx, domain.User{DirectoryID: dirAlice, Username: userAlice})
	if err != nil {
		t.Fatal(err)
	}

	bobID, err := users.Upsert(ctx, domain.User{DirectoryID: "dir-b", Username: "bob"})
	if err != nil {
		t.Fatal(err)
	}

	if len(pending()) != 0 {
		t.Fatalf("pending before any disable: %v", pending())
	}

	// Disabling records the event with the user's directory ID.
	for _, id := range []string{aliceID, bobID} {
		if err := users.Disable(ctx, id); err != nil {
			t.Fatal(err)
		}
	}

	got := pending()
	if len(got) != 2 || got[0].DirectoryID != dirAlice || got[1].DirectoryID != "dir-b" || got[0].Revoked || got[0].At.IsZero() {
		t.Fatalf("pending: %+v", got)
	}

	first := got[0]

	if err := outbox.MarkRevoked(ctx, first); err != nil {
		t.Fatal(err)
	}

	if got := pending(); !got[0].Revoked || got[1].Revoked {
		t.Errorf("after MarkRevoked: %+v", got)
	}

	// Alice comes back and goes again before the first event is delivered:
	// the later event starts over, and the first one's updates miss it.
	if _, err := users.Upsert(ctx, domain.User{DirectoryID: dirAlice, Username: userAlice}); err != nil {
		t.Fatal(err)
	}

	if err := users.Disable(ctx, aliceID); err != nil {
		t.Fatal(err)
	}

	if err := outbox.Delete(ctx, first); err != nil {
		t.Fatal(err)
	}

	if err := outbox.MarkRevoked(ctx, first); err != nil {
		t.Fatal(err)
	}

	got = pending()

	var later domain.DisabledUserEvent

	for _, e := range got {
		if e.DirectoryID == dirAlice {
			later = e
		}
	}

	if len(got) != 2 || later.Revoked || !later.At.After(first.At) {
		t.Fatalf("after disabling again: %+v (first %+v)", got, first)
	}

	for _, e := range got {
		if err := outbox.Delete(ctx, e); err != nil {
			t.Fatal(err)
		}
	}

	if len(pending()) != 0 {
		t.Errorf("pending after delivery: %+v", pending())
	}

	// A failed disable records nothing.
	if err := users.Disable(ctx, "0196f3a0-0000-7000-8000-00000000dead"); err == nil {
		t.Error("disabling an unknown user succeeded")
	}

	if len(pending()) != 0 {
		t.Errorf("pending after a failed disable: %+v", pending())
	}
}

// Disabling a user in the directory sync revokes their static tokens once
// the relay delivers the event.
func TestDisabledUserRelay_RevokesTokens(t *testing.T) {
	t.Parallel()

	pool := newPool(t)
	ctx := domain.WithActor(t.Context(), domain.SystemActor)
	users := postgres.NewUserRepository(pool)
	apiTokens := apitoken.New(pool, domain.ServiceName, nil)

	id, err := users.Upsert(ctx, domain.User{DirectoryID: dirAlice, Username: userAlice})
	if err != nil {
		t.Fatal(err)
	}

	_, secret, err := apiTokens.Issue(ctx, apitoken.Spec{Owner: dirAlice, Name: "script", CreatedBy: dirAlice})
	if err != nil {
		t.Fatal(err)
	}

	if err := users.Disable(ctx, id); err != nil {
		t.Fatal(err)
	}

	outbox := postgres.NewDisabledUserOutbox(pool)
	usecase.NewDisabledUserRelay(outbox, tokens.NewStore(pool), nil, slog.New(slog.DiscardHandler)).DeliverOnce(ctx)

	if _, err := apiTokens.Authenticate(ctx, secret); !errors.Is(err, tokens.ErrUnauthenticated) {
		t.Errorf("token of a disabled user: %v, want revoked", err)
	}

	if list, err := outbox.Pending(ctx); err != nil || len(list) != 0 {
		t.Errorf("pending after delivery: %v, %v", list, err)
	}
}
