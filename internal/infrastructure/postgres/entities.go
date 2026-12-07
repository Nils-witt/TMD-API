package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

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

// rowUpdate describes an update of one row read under FOR UPDATE: lockSQL
// and readSQL select the row by $1, updateSQL stores it with the id as $1 and
// args as the following parameters.
type rowUpdate[T any] struct {
	what      string
	lockSQL   string
	readSQL   string
	updateSQL string
	scan      func(pgx.Row) (T, error)
	args      func(T) []any
}

// run locks the row id, lets fn change it, stores it and returns the row as
// stored.
func (u rowUpdate[T]) run(ctx context.Context, pool *pgxpool.Pool, id string, fn func(*T) error) (T, error) {
	var out T

	err := writeTx(ctx, pool, func(tx pgx.Tx) error {
		v, err := scanOne(tx.QueryRow(ctx, u.lockSQL, id), u.scan, u.what, id)
		if err != nil {
			return err
		}

		if err := fn(&v); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, u.updateSQL, append([]any{id}, u.args(v)...)...); err != nil {
			return mapWriteErr(err)
		}

		out, err = scanOne(tx.QueryRow(ctx, u.readSQL, id), u.scan, u.what, id)

		return err
	})

	return out, err
}

// queryStringMap returns the two text columns of every row of query as a
// map from the first to the second.
func queryStringMap(ctx context.Context, pool *pgxpool.Pool, query, what string) (map[string]string, error) {
	rows, err := pool.Query(ctx, query)
	if err != nil {
		return nil, fmt.Errorf("listing %s: %w", what, err)
	}

	out := map[string]string{}

	var k, v string
	if _, err := pgx.ForEachRow(rows, []any{&k, &v}, func() error {
		out[k] = v
		return nil
	}); err != nil {
		return nil, fmt.Errorf("listing %s: %w", what, err)
	}

	return out, nil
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
