package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// TextBlockRepository implements usecase.TextBlockRepository.
type TextBlockRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.TextBlockRepository = (*TextBlockRepository)(nil)

// NewTextBlockRepository creates a TextBlockRepository.
func NewTextBlockRepository(pool *pgxpool.Pool) *TextBlockRepository {
	return &TextBlockRepository{pool: pool}
}

const fieldLogbookTypeID = "logbook_type_id"

var selectTextBlocks = `SELECT b.id::text, b.name, b.text, coalesce(b.logbook_type::text, ''), ` + metaColumns("b") +
	` FROM text_blocks b WHERE b.deleted_at IS NULL`

func scanTextBlock(row pgx.Row) (domain.TextBlock, error) {
	var b domain.TextBlock
	if err := row.Scan(append([]any{&b.ID, &b.Name, &b.Text, &b.LogbookTypeID}, metaDest(&b.Meta)...)...); err != nil {
		return domain.TextBlock{}, fmt.Errorf("scanning text block: %w", err)
	}

	return b, nil
}

// List returns a page of active text blocks, newest first.
func (r *TextBlockRepository) List(ctx context.Context, p domain.Page) ([]domain.TextBlock, error) {
	rows, err := r.pool.Query(ctx, selectTextBlocks+`
  AND ($1::uuid IS NULL OR b.id < $1)
ORDER BY b.id DESC LIMIT $2`, nullIfEmpty(p.Before), p.Limit)

	return collect(rows, err, scanTextBlock, "text blocks")
}

// Get returns the active text block with the UUID id.
func (r *TextBlockRepository) Get(ctx context.Context, id string) (domain.TextBlock, error) {
	return scanOne(r.pool.QueryRow(ctx, selectTextBlocks+` AND b.id = $1::uuid`, id), scanTextBlock, "text block", id)
}

// Create inserts b; its logbook type, if any, must be active.
func (r *TextBlockRepository) Create(ctx context.Context, b domain.TextBlock) (domain.TextBlock, error) {
	var out domain.TextBlock

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		if b.LogbookTypeID != "" {
			if err := requireActive(ctx, tx, "logbook_types", fieldLogbookTypeID, b.LogbookTypeID); err != nil {
				return err
			}
		}

		var id string
		if err := tx.QueryRow(ctx, `INSERT INTO text_blocks (name, text, logbook_type) VALUES ($1, $2, $3::uuid) RETURNING id::text`,
			b.Name, b.Text, nullIfEmpty(b.LogbookTypeID)).Scan(&id); err != nil {
			return mapWriteErr(err)
		}

		var err error

		out, err = scanOne(tx.QueryRow(ctx, selectTextBlocks+` AND b.id = $1::uuid`, id), scanTextBlock, "text block", id)

		return err
	})

	return out, err
}

// Update changes the active text block with the UUID id as fn decides. A new
// logbook type must be active; an unchanged one is kept even if deleted since.
func (r *TextBlockRepository) Update(ctx context.Context, id string, fn func(*domain.TextBlock) error) (domain.TextBlock, error) {
	var out domain.TextBlock

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		b, err := scanOne(tx.QueryRow(ctx, selectTextBlocks+` AND b.id = $1::uuid FOR UPDATE`, id), scanTextBlock, "text block", id)
		if err != nil {
			return err
		}

		oldType := b.LogbookTypeID
		if err := fn(&b); err != nil {
			return err
		}

		if b.LogbookTypeID != oldType && b.LogbookTypeID != "" {
			if err := requireActive(ctx, tx, "logbook_types", fieldLogbookTypeID, b.LogbookTypeID); err != nil {
				return err
			}
		}

		if _, err := tx.Exec(ctx, `UPDATE text_blocks SET name = $2, text = $3, logbook_type = $4::uuid WHERE id = $1::uuid`,
			id, b.Name, b.Text, nullIfEmpty(b.LogbookTypeID)); err != nil {
			return mapWriteErr(err)
		}

		out, err = scanOne(tx.QueryRow(ctx, selectTextBlocks+` AND b.id = $1::uuid`, id), scanTextBlock, "text block", id)

		return err
	})

	return out, err
}

// Delete soft-deletes the active text block with the UUID id.
func (r *TextBlockRepository) Delete(ctx context.Context, id string) error {
	return writeTx(ctx, r.pool, func(tx pgx.Tx) error { return softDelete(ctx, tx, "text_blocks", id) })
}
