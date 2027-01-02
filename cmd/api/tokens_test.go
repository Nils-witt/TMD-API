package main

import (
	"context"
	"testing"
	"time"

	"nilswitt.dev/tmd-kit/tokens"
	"nilswitt.dev/tmd-kit/tokens/tokenhttp"

	"nilswitt.dev/tmd-api/internal/domain"
)

type fakeAudit struct{ entries []domain.AuditEntry }

func (f *fakeAudit) Record(_ context.Context, e domain.AuditEntry) error {
	f.entries = append(f.entries, e)
	return nil
}

func TestRecordTokenChanges(t *testing.T) {
	t.Parallel()

	expires := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	audit := &fakeAudit{}
	record := recordTokenChanges(audit, testLog())

	record(t.Context(), tokenhttp.Change{
		Action: tokenhttp.ActionIssue, Kind: tokens.KindMCP, TokenID: "t1", Owner: "u1", Name: "Claude",
		Scopes: []string{"missions.view"}, ExpiresAt: &expires,
	})
	record(t.Context(), tokenhttp.Change{Action: tokenhttp.ActionRevoke, Kind: tokens.KindAPI, TokenID: "t2", Owner: "u1"})

	if len(audit.entries) != 2 {
		t.Fatalf("entries = %+v, want 2", audit.entries)
	}

	issued, revoked := audit.entries[0], audit.entries[1]
	if issued.EntityType != domain.EntityMCPTokens || issued.EntityID != "t1" || issued.Action != domain.AuditCreate ||
		issued.Changes["name"].New != "Claude" || issued.Changes["scopes"].New == nil || issued.Changes["expires_at"].New == nil {
		t.Errorf("issued = %+v", issued)
	}

	if revoked.EntityType != domain.EntityAPITokens || revoked.EntityID != "t2" || revoked.Action != domain.AuditDelete {
		t.Errorf("revoked = %+v", revoked)
	}
}
