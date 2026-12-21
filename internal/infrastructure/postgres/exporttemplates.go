package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/usecase"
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

// signatureFieldJSON is a stored signature field of a template or report.
type signatureFieldJSON struct {
	Name       string     `json:"name"`
	Label      string     `json:"label"`
	UserID     *string    `json:"user_id"`
	Required   bool       `json:"required"`
	Signed     bool       `json:"signed"`
	SignerName string     `json:"signer_name"`
	SignedAt   *time.Time `json:"signed_at"`
}

func (f signatureFieldJSON) field() domain.SignatureField {
	return domain.SignatureField{Name: f.Name, Label: f.Label, UserID: deref(f.UserID), Required: f.Required}
}

var selectExportTemplates = `SELECT t.id::text, t.name, t.source,
       t.embed_logbook, t.embed_tasks, t.embed_files, t.embed_revoked_files, t.embed_media_types,
       coalesce((SELECT array_agg(ft.file_type::text ORDER BY ft.file_type) FROM export_template_file_types ft
                  WHERE ft.template = t.id), '{}'),
       coalesce((SELECT jsonb_agg(jsonb_build_object('name', f.name, 'label', f.label, 'user_id', f.user_id,
                                                     'required', f.required) ORDER BY f.position)
                   FROM export_template_signature_fields f WHERE f.template = t.id), '[]'), ` + metaColumns("t") +
	` FROM export_templates t WHERE t.deleted_at IS NULL`

func scanExportTemplate(row pgx.Row) (domain.ExportTemplate, error) {
	var (
		t      domain.ExportTemplate
		fields []byte
	)

	e := &t.Embeds
	dest := []any{
		&t.ID, &t.Name, &t.Source,
		&e.Logbook, &e.Tasks, &e.Files, &e.RevokedFiles, &e.MediaTypes, &e.FileTypes, &fields,
	}

	if err := row.Scan(append(dest, metaDest(&t.Meta)...)...); err != nil {
		return domain.ExportTemplate{}, fmt.Errorf("scanning export template: %w", err)
	}

	var stored []signatureFieldJSON
	if err := json.Unmarshal(fields, &stored); err != nil {
		return domain.ExportTemplate{}, fmt.Errorf("decoding signature fields of export template %s: %w", t.ID, err)
	}

	t.SignatureFields = make([]domain.SignatureField, len(stored))
	for i, f := range stored {
		t.SignatureFields[i] = f.field()
	}

	return t, nil
}

// writeExportTemplateLists replaces the file types and signature fields of
// the template id, old so far, with those of t. Added file types must be
// active; the users must exist (foreign keys). Unchanged signature fields are
// left alone, so the audit log only records changes.
func writeExportTemplateLists(ctx context.Context, tx pgx.Tx, id string, old, t domain.ExportTemplate) error {
	if _, err := tx.Exec(ctx, `DELETE FROM export_template_file_types
WHERE template = $1::uuid AND file_type <> ALL ($2::uuid[])`, id, groupsArg(t.Embeds.FileTypes)); err != nil {
		return mapWriteErr(err)
	}

	for _, ft := range t.Embeds.FileTypes {
		if slices.Contains(old.Embeds.FileTypes, ft) {
			continue
		}

		if err := requireActive(ctx, tx, "file_types", "embeds.file_types", ft); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `INSERT INTO export_template_file_types (template, file_type)
VALUES ($1::uuid, $2::uuid) ON CONFLICT DO NOTHING`, id, ft); err != nil {
			return mapWriteErr(err)
		}
	}

	if slices.Equal(old.SignatureFields, t.SignatureFields) {
		return nil
	}

	// Replaced as a whole: positions and names move together.
	if _, err := tx.Exec(ctx, `DELETE FROM export_template_signature_fields WHERE template = $1::uuid`, id); err != nil {
		return mapWriteErr(err)
	}

	for i, f := range t.SignatureFields {
		if _, err := tx.Exec(ctx, `INSERT INTO export_template_signature_fields (template, position, name, label, user_id, required)
VALUES ($1::uuid, $2, $3, $4, $5::uuid, $6)`, id, i, f.Name, f.Label, nullIfEmpty(f.UserID), f.Required); err != nil {
			return mapWriteErr(err)
		}
	}

	return nil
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

		e := t.Embeds
		if err := tx.QueryRow(ctx, `INSERT INTO export_templates
    (name, source, embed_logbook, embed_tasks, embed_files, embed_revoked_files, embed_media_types)
VALUES ($1, $2, $3, $4, $5, $6, $7::text[]) RETURNING id::text`,
			t.Name, t.Source, e.Logbook, e.Tasks, e.Files, e.RevokedFiles, groupsArg(e.MediaTypes)).Scan(&id); err != nil {
			return mapWriteErr(err)
		}

		if err := writeExportTemplateLists(ctx, tx, id, domain.ExportTemplate{}, t); err != nil {
			return err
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
		t, err := scanOne(tx.QueryRow(ctx, selectExportTemplates+` AND t.id = $1::uuid FOR UPDATE OF t`, id),
			scanExportTemplate, "export template", id)
		if err != nil {
			return err
		}

		old := t
		old.Embeds.FileTypes = slices.Clone(t.Embeds.FileTypes)
		old.SignatureFields = slices.Clone(t.SignatureFields)

		if err := fn(&t); err != nil {
			return err
		}

		e := t.Embeds
		if _, err := tx.Exec(ctx, `UPDATE export_templates SET name = $2, source = $3, embed_logbook = $4, embed_tasks = $5,
    embed_files = $6, embed_revoked_files = $7, embed_media_types = $8::text[]
WHERE id = $1::uuid`, id, t.Name, t.Source, e.Logbook, e.Tasks, e.Files, e.RevokedFiles, groupsArg(e.MediaTypes)); err != nil {
			return mapWriteErr(err)
		}

		if err := writeExportTemplateLists(ctx, tx, id, old, t); err != nil {
			return err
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
