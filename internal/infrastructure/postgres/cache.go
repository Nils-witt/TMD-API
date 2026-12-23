package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nilswitt.dev/tmd-api/internal/usecase"
)

// NotifyChanges announces the changed tables on the changes channel, which
// the audit triggers do at the cloud: they do not run when a cache applies
// changes. It fits replica.FollowerOptions.OnApplied.
func NotifyChanges(ctx context.Context, tx pgx.Tx, tables []string) error {
	if _, err := tx.Exec(ctx, `SELECT pg_notify($1, t) FROM unnest($2::text[]) AS t`, changesChannel, tables); err != nil {
		return fmt.Errorf("postgres: announcing changes: %w", err)
	}

	return nil
}

// BlobIndex implements usecase.BlobIndex.
type BlobIndex struct {
	pool *pgxpool.Pool
}

var _ usecase.BlobIndex = (*BlobIndex)(nil)

// NewBlobIndex creates a BlobIndex.
func NewBlobIndex(pool *pgxpool.Pool) *BlobIndex {
	return &BlobIndex{pool: pool}
}

// BlobDigests returns the digests of the files of missions, then reports,
// then messages, each from the newest.
func (i *BlobIndex) BlobDigests(ctx context.Context) ([]string, error) {
	rows, err := i.pool.Query(ctx, `SELECT digest FROM (
  SELECT digest, 1 AS class, id FROM log_files
  UNION ALL SELECT coalesce(signed_digest, pdf_digest), 2, id FROM reports
  UNION ALL SELECT pdf_digest, 3, id FROM reports
  UNION ALL SELECT digest, 4, id FROM message_files
) AS files GROUP BY digest ORDER BY min(class), max(id::text) DESC`)
	if err != nil {
		return nil, fmt.Errorf("postgres: listing files: %w", err)
	}

	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, fmt.Errorf("postgres: listing files: %w", err)
	}

	return out, nil
}
