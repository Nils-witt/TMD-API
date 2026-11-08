package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// metaColumns returns the bookkeeping columns of the table alias a, in the
// order scanned by metaDest.
func metaColumns(a string) string {
	return a + ".created_at, " + a + ".created_by, " + a + ".updated_at, " + a + ".updated_by"
}

func metaDest(m *domain.Meta) []any {
	return []any{&m.CreatedAt, &m.CreatedBy, &m.UpdatedAt, &m.UpdatedBy}
}

// mapWriteErr translates constraint violations into domain errors.
func mapWriteErr(err error) error {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return err
	}
	switch pgErr.Code {
	case "23505": // unique_violation
		return fmt.Errorf("%w: name already exists", domain.ErrDuplicate)
	case "23503": // foreign_key_violation
		return fmt.Errorf("%w: referenced entity does not exist", domain.ErrInvalidReference)
	case "23514": // check_violation
		return fmt.Errorf("%w: %s", domain.ErrInvalid, pgErr.Message)
	default:
		return err
	}
}

// requireActive fails with domain.ErrInvalidReference unless table holds an
// active row with the id. The row is locked against deletion until the
// transaction ends. table must be a constant.
func requireActive(ctx context.Context, tx pgx.Tx, table, field, id string) error {
	var one int
	err := tx.QueryRow(ctx, `SELECT 1 FROM `+table+` WHERE id = $1::uuid AND deleted_at IS NULL FOR SHARE`, id).Scan(&one)
	if notFound(err) {
		return fmt.Errorf("%w: %s %q does not exist", domain.ErrInvalidReference, field, id)
	}
	if err != nil {
		return fmt.Errorf("checking %s %q: %w", field, id, err)
	}
	return nil
}

// softDelete sets deleted_at of the active row with the id, or fails with
// domain.ErrNotFound. table must be a constant.
func softDelete(ctx context.Context, tx pgx.Tx, table, id string) error {
	tag, err := tx.Exec(ctx, `UPDATE `+table+` SET deleted_at = now() WHERE id = $1::uuid AND deleted_at IS NULL`, id)
	if notFound(err) || (err == nil && tag.RowsAffected() == 0) {
		return fmt.Errorf("%w: %q", domain.ErrNotFound, id)
	}
	if err != nil {
		return fmt.Errorf("deleting %q from %s: %w", id, table, err)
	}
	return nil
}

// scanOne scans a single row and maps "no row" (or a malformed UUID) to
// domain.ErrNotFound.
func scanOne[T any](row pgx.Row, scan func(pgx.Row) (T, error), what, id string) (T, error) {
	v, err := scan(row)
	if notFound(err) {
		var zero T
		return zero, fmt.Errorf("%w: %s %q", domain.ErrNotFound, what, id)
	}
	if err != nil {
		var zero T
		return zero, fmt.Errorf("selecting %s %q: %w", what, id, err)
	}
	return v, nil
}

// collect scans all rows.
func collect[T any](rows pgx.Rows, err error, scan func(pgx.Row) (T, error), what string) ([]T, error) {
	if err != nil {
		return nil, fmt.Errorf("listing %s: %w", what, err)
	}
	items, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (T, error) { return scan(row) })
	if err != nil {
		return nil, fmt.Errorf("scanning %s: %w", what, err)
	}
	return items, nil
}
