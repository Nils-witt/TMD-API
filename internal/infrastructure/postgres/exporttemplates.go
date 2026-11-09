package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// ExportTemplateRepository implements usecase.ExportTemplateRepository.
type ExportTemplateRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.ExportTemplateRepository = (*ExportTemplateRepository)(nil)

// NewExportTemplateRepository creates an ExportTemplateRepository.
func NewExportTemplateRepository(pool *pgxpool.Pool) *ExportTemplateRepository {
	return &ExportTemplateRepository{pool: pool}
}

var selectExportTemplates = `SELECT t.id::text, t.name, t.source, ` + metaColumns("t") +
	` FROM export_templates t WHERE t.deleted_at IS NULL`

func scanExportTemplate(row pgx.Row) (domain.ExportTemplate, error) {
	var t domain.ExportTemplate
	if err := row.Scan(append([]any{&t.ID, &t.Name, &t.Source}, metaDest(&t.Meta)...)...); err != nil {
		return domain.ExportTemplate{}, fmt.Errorf("scanning export template: %w", err)
	}
	return t, nil
}

// List returns a page of active export templates, newest first.
func (r *ExportTemplateRepository) List(ctx context.Context, p domain.Page) ([]domain.ExportTemplate, error) {
	rows, err := r.pool.Query(ctx, selectExportTemplates+`
  AND ($1::uuid IS NULL OR t.id < $1)
ORDER BY t.id DESC LIMIT $2`, nullIfEmpty(p.Before), p.Limit)
	return collect(rows, err, scanExportTemplate, "export templates")
}

// Get returns the active export template with the UUID id.
func (r *ExportTemplateRepository) Get(ctx context.Context, id string) (domain.ExportTemplate, error) {
	return scanOne(r.pool.QueryRow(ctx, selectExportTemplates+` AND t.id = $1::uuid`, id), scanExportTemplate, "export template", id)
}

// Create inserts t.
func (r *ExportTemplateRepository) Create(ctx context.Context, t domain.ExportTemplate) (domain.ExportTemplate, error) {
	var out domain.ExportTemplate
	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		var id string
		if err := tx.QueryRow(ctx, `INSERT INTO export_templates (name, source) VALUES ($1, $2) RETURNING id::text`,
			t.Name, t.Source).Scan(&id); err != nil {
			return mapWriteErr(err)
		}
		var err error
		out, err = scanOne(tx.QueryRow(ctx, selectExportTemplates+` AND t.id = $1::uuid`, id), scanExportTemplate, "export template", id)
		return err
	})
	return out, err
}

// Update changes the active export template with the UUID id as fn decides.
func (r *ExportTemplateRepository) Update(ctx context.Context, id string, fn func(*domain.ExportTemplate) error) (domain.ExportTemplate, error) {
	var out domain.ExportTemplate
	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		t, err := scanOne(tx.QueryRow(ctx, selectExportTemplates+` AND t.id = $1::uuid FOR UPDATE`, id), scanExportTemplate, "export template", id)
		if err != nil {
			return err
		}
		if err := fn(&t); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE export_templates SET name = $2, source = $3 WHERE id = $1::uuid`,
			id, t.Name, t.Source); err != nil {
			return mapWriteErr(err)
		}
		out, err = scanOne(tx.QueryRow(ctx, selectExportTemplates+` AND t.id = $1::uuid`, id), scanExportTemplate, "export template", id)
		return err
	})
	return out, err
}

// Delete soft-deletes the active export template with the UUID id.
func (r *ExportTemplateRepository) Delete(ctx context.Context, id string) error {
	return writeTx(ctx, r.pool, func(tx pgx.Tx) error { return softDelete(ctx, tx, "export_templates", id) })
}
