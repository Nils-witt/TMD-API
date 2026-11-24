package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/slicesx"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// BackupInstanceRepository implements usecase.BackupInstanceRepository.
type BackupInstanceRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.BackupInstanceRepository = (*BackupInstanceRepository)(nil)

// NewBackupInstanceRepository creates a BackupInstanceRepository.
func NewBackupInstanceRepository(pool *pgxpool.Pool) *BackupInstanceRepository {
	return &BackupInstanceRepository{pool: pool}
}

var selectBackupInstances = `SELECT b.id::text, b.name, b.url, b.jobs,
  EXISTS (SELECT 1 FROM backup_instance_tokens t WHERE t.instance_id = b.id), ` + metaColumns("b") +
	` FROM backup_instances b WHERE b.deleted_at IS NULL`

func scanBackupInstance(row pgx.Row) (domain.BackupInstance, error) {
	var b domain.BackupInstance
	if err := row.Scan(append([]any{&b.ID, &b.Name, &b.URL, &b.Jobs, &b.HasToken}, metaDest(&b.Meta)...)...); err != nil {
		return domain.BackupInstance{}, fmt.Errorf("scanning backup instance: %w", err)
	}
	b.Jobs = slicesx.NonNil(b.Jobs)
	return b, nil
}

// List returns every active instance by name.
func (r *BackupInstanceRepository) List(ctx context.Context) ([]domain.BackupInstance, error) {
	rows, err := r.pool.Query(ctx, selectBackupInstances+` ORDER BY lower(b.name), b.id`)
	return collect(rows, err, scanBackupInstance, "backup instances")
}

// Get returns the active instance with the UUID id.
func (r *BackupInstanceRepository) Get(ctx context.Context, id string) (domain.BackupInstance, error) {
	return scanOne(r.pool.QueryRow(ctx, selectBackupInstances+` AND b.id = $1::uuid`, id), scanBackupInstance, "backup instance", id)
}

// Create inserts b with its token.
func (r *BackupInstanceRepository) Create(ctx context.Context, b domain.BackupInstance, token string) (domain.BackupInstance, error) {
	var out domain.BackupInstance
	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		var id string
		if err := tx.QueryRow(ctx, `INSERT INTO backup_instances (name, url, jobs) VALUES ($1, $2, $3) RETURNING id::text`,
			b.Name, b.URL, b.Jobs).Scan(&id); err != nil {
			return mapWriteErr(err)
		}
		if err := putBackupToken(ctx, tx, id, token); err != nil {
			return err
		}
		var err error
		out, err = scanOne(tx.QueryRow(ctx, selectBackupInstances+` AND b.id = $1::uuid`, id), scanBackupInstance, "backup instance", id)
		return err
	})
	return out, err
}

// Update changes the active instance with the UUID id as fn decides and
// replaces its token unless token is nil.
func (r *BackupInstanceRepository) Update(ctx context.Context, id string, fn func(*domain.BackupInstance) error, token *string) (domain.BackupInstance, error) {
	var out domain.BackupInstance
	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		b, err := scanOne(tx.QueryRow(ctx, selectBackupInstances+` AND b.id = $1::uuid FOR UPDATE OF b`, id), scanBackupInstance, "backup instance", id)
		if err != nil {
			return err
		}
		if err := fn(&b); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE backup_instances SET name = $2, url = $3, jobs = $4 WHERE id = $1::uuid`,
			id, b.Name, b.URL, b.Jobs); err != nil {
			return mapWriteErr(err)
		}
		if token != nil {
			if err := putBackupToken(ctx, tx, id, *token); err != nil {
				return err
			}
		}
		out, err = scanOne(tx.QueryRow(ctx, selectBackupInstances+` AND b.id = $1::uuid`, id), scanBackupInstance, "backup instance", id)
		return err
	})
	return out, err
}

// Delete soft-deletes the active instance with the UUID id and drops its
// token, which nothing reads any more.
func (r *BackupInstanceRepository) Delete(ctx context.Context, id string) error {
	return writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		if err := softDelete(ctx, tx, "backup_instances", id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM backup_instance_tokens WHERE instance_id = $1::uuid`, id); err != nil {
			return fmt.Errorf("deleting backup token: %w", err)
		}
		return nil
	})
}

// Tokens returns the token of each active instance by id.
func (r *BackupInstanceRepository) Tokens(ctx context.Context) (map[string]string, error) {
	rows, err := r.pool.Query(ctx, `SELECT t.instance_id::text, t.token FROM backup_instance_tokens t
JOIN backup_instances b ON b.id = t.instance_id WHERE b.deleted_at IS NULL`)
	if err != nil {
		return nil, fmt.Errorf("listing backup tokens: %w", err)
	}
	out := map[string]string{}
	var id, token string
	if _, err := pgx.ForEachRow(rows, []any{&id, &token}, func() error {
		out[id] = token
		return nil
	}); err != nil {
		return nil, fmt.Errorf("listing backup tokens: %w", err)
	}
	return out, nil
}

func putBackupToken(ctx context.Context, tx pgx.Tx, id, token string) error {
	if _, err := tx.Exec(ctx, `INSERT INTO backup_instance_tokens (instance_id, token) VALUES ($1::uuid, $2)
ON CONFLICT (instance_id) DO UPDATE SET token = EXCLUDED.token`, id, token); err != nil {
		return fmt.Errorf("storing backup token: %w", mapWriteErr(err))
	}
	return nil
}
