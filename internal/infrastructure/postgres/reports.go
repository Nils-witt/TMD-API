package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// ReportRepository implements usecase.ReportRepository. Reports stay visible
// after their mission or template is deleted.
type ReportRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.ReportRepository = (*ReportRepository)(nil)

// NewReportRepository creates a ReportRepository.
func NewReportRepository(pool *pgxpool.Pool) *ReportRepository {
	return &ReportRepository{pool: pool}
}

// embeddedFileJSON is a file a report's PDF attaches (an element of
// reports.embeds).
type embeddedFileJSON struct {
	Name      string `json:"name"`
	MediaType string `json:"media_type"`
	Size      int64  `json:"size"`
	Digest    string `json:"digest"`
}

// signatureJSON is a stored signature (a report_signatures row).
type signatureJSON struct {
	UserID   *string   `json:"user_id"`
	Name     string    `json:"name"`
	SignedAt time.Time `json:"signed_at"`
}

var selectReports = `SELECT r.id::text, r.mission::text, r.template::text, r.pdf_digest, r.pdf_size, r.data,
       r.signed_digest, r.signed_size,
       (SELECT jsonb_agg(jsonb_build_object('user_id', s.user_id, 'name', s.name, 'signed_at', s.signed_at) ORDER BY s.position)
          FROM report_signatures s WHERE s.report = r.id),
       r.signed_note, r.signed_by, r.signed_at,
       coalesce((SELECT array_agg(u.user_id::text ORDER BY u.user_id) FROM report_shared_users u WHERE u.report = r.id), '{}'),
       r.shared_groups, r.embeds,
       coalesce((SELECT jsonb_agg(jsonb_build_object('name', f.name, 'label', f.label, 'user_id', f.user_id,
                                                     'required', f.required, 'signed', f.signed,
                                                     'signer_name', f.signer_name, 'signed_at', f.signed_at)
                                  ORDER BY f.position)
                   FROM report_signature_fields f WHERE f.report = r.id), '[]'), ` + metaColumns("r") + `
FROM reports r WHERE r.deleted_at IS NULL`

func scanReport(row pgx.Row) (domain.Report, error) {
	var (
		r          domain.Report
		digest     *string
		size       *int64
		signatures []byte
		embeds     []byte
		fields     []byte
		note, by   *string
		at         *time.Time
	)

	dest := []any{
		&r.ID, &r.MissionID, &r.TemplateID, &r.PDFDigest, &r.PDFSize, &r.Data,
		&digest, &size, &signatures, &note, &by, &at, &r.SharedUsers, &r.SharedGroups, &embeds, &fields,
	}
	if err := row.Scan(append(dest, metaDest(&r.Meta)...)...); err != nil {
		return domain.Report{}, fmt.Errorf("scanning report: %w", err)
	}

	if err := decodeReportContents(&r, embeds, fields); err != nil {
		return domain.Report{}, err
	}

	if digest == nil {
		return r, nil
	}

	if signatures == nil {
		signatures = []byte("[]") // signed without signatures
	}

	var sigs []signatureJSON

	if err := json.Unmarshal(signatures, &sigs); err != nil {
		return domain.Report{}, fmt.Errorf("decoding signatures of report %s: %w", r.ID, err)
	}

	s := &domain.ReportSigning{Digest: *digest, Size: deref(size), Note: deref(note), UploadedBy: deref(by), UploadedAt: deref(at)}

	s.Signatures = make([]domain.Signature, len(sigs))
	for i, x := range sigs {
		s.Signatures[i] = domain.Signature{UserID: deref(x.UserID), Name: x.Name, SignedAt: x.SignedAt}
	}

	r.Signed = s

	return r, nil
}

// decodeReportContents sets the embedded files and signature fields of r
// from their stored JSON.
func decodeReportContents(r *domain.Report, embeds, fields []byte) error {
	var files []embeddedFileJSON
	if err := json.Unmarshal(embeds, &files); err != nil {
		return fmt.Errorf("decoding embeds of report %s: %w", r.ID, err)
	}

	r.Embedded = make([]domain.EmbeddedFile, len(files))
	for i, f := range files {
		r.Embedded[i] = domain.EmbeddedFile{Name: f.Name, MediaType: f.MediaType, Size: f.Size, Digest: f.Digest}
	}

	var stored []signatureFieldJSON
	if err := json.Unmarshal(fields, &stored); err != nil {
		return fmt.Errorf("decoding signature fields of report %s: %w", r.ID, err)
	}

	r.SignatureFields = make([]domain.ReportSignatureField, len(stored))
	for i, f := range stored {
		r.SignatureFields[i] = domain.ReportSignatureField{
			SignatureField: f.field(), Signed: f.Signed, SignerName: f.SignerName, SignedAt: f.SignedAt,
		}
	}

	return nil
}

func deref[T any](p *T) T {
	var zero T
	if p == nil {
		return zero
	}

	return *p
}

// List returns the reports f selects, newest first. A viewer other than an
// admin sees the reports they created, sign as a user, or that are shared with
// them or one of their groups.
func (r *ReportRepository) List(ctx context.Context, f domain.ReportFilter) ([]domain.Report, error) {
	rows, err := r.pool.Query(ctx, selectReports+`
  AND ($1::uuid IS NULL OR r.mission = $1)
  AND ($2::boolean IS NULL OR (r.signed_digest IS NOT NULL) = $2)
  AND ($3 OR r.created_by = $4 OR r.shared_groups && $8::text[]
       OR ($7::uuid IS NOT NULL AND (
           EXISTS (SELECT 1 FROM report_signatures s WHERE s.report = r.id AND s.user_id = $7::uuid)
           OR EXISTS (SELECT 1 FROM report_shared_users u WHERE u.report = r.id AND u.user_id = $7::uuid))))
  AND ($5::uuid IS NULL OR r.id < $5)
ORDER BY r.id DESC LIMIT $6`,
		nullIfEmpty(f.MissionID), f.Signed, f.Viewer.IsAdmin, f.Viewer.Username, nullIfEmpty(f.Before), f.Limit,
		nullIfEmpty(f.Viewer.UserID), groupsArg(f.Viewer.Groups))

	return collect(rows, err, scanReport, "reports")
}

// Get returns the report with the UUID id.
func (r *ReportRepository) Get(ctx context.Context, id string) (domain.Report, error) {
	return scanOne(r.pool.QueryRow(ctx, selectReports+` AND r.id = $1::uuid`, id), scanReport, "report", id)
}

// Create inserts rep, of an active mission made with an active template.
func (r *ReportRepository) Create(ctx context.Context, rep domain.Report) (domain.Report, error) {
	var out domain.Report

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		if err := requireActive(ctx, tx, "missions", "mission", rep.MissionID); err != nil {
			return err
		}

		if err := requireActive(ctx, tx, "export_templates", "template", rep.TemplateID); err != nil {
			return err
		}

		files := make([]embeddedFileJSON, len(rep.Embedded))
		for i, f := range rep.Embedded {
			files[i] = embeddedFileJSON{Name: f.Name, MediaType: f.MediaType, Size: f.Size, Digest: f.Digest}
		}

		embeds, err := json.Marshal(files)
		if err != nil {
			return fmt.Errorf("encoding report embeds: %w", err)
		}

		var id string
		if err := tx.QueryRow(ctx, `INSERT INTO reports (mission, template, pdf_digest, pdf_size, data, embeds)
VALUES ($1::uuid, $2::uuid, $3, $4, $5, $6) RETURNING id::text`,
			rep.MissionID, rep.TemplateID, rep.PDFDigest, rep.PDFSize, rep.Data, embeds).Scan(&id); err != nil {
			return mapWriteErr(err)
		}

		for i, f := range rep.SignatureFields {
			if _, err := tx.Exec(ctx, `INSERT INTO report_signature_fields (report, position, name, label, user_id, required)
VALUES ($1::uuid, $2, $3, $4, $5::uuid, $6)`, id, i, f.Name, f.Label, nullIfEmpty(f.UserID), f.Required); err != nil {
				return mapWriteErr(err)
			}
		}

		out, err = scanOne(tx.QueryRow(ctx, selectReports+` AND r.id = $1::uuid`, id), scanReport, "report", id)

		return err
	})

	return out, err
}

// Sign stores s as the signed report of the report with the UUID id once check
// approved it.
func (r *ReportRepository) Sign(ctx context.Context, id string, s domain.ReportSigning, check func(domain.Report) error) (domain.Report, error) {
	var out domain.Report

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		rep, err := scanOne(tx.QueryRow(ctx, selectReports+` AND r.id = $1::uuid FOR UPDATE`, id), scanReport, "report", id)
		if err != nil {
			return err
		}

		if err := check(rep); err != nil {
			return err
		}

		tag, err := tx.Exec(ctx, `UPDATE reports SET signed_digest = $2, signed_size = $3,
    signed_note = $4, signed_by = $5, signed_at = now()
WHERE id = $1::uuid AND signed_digest IS NULL`, id, s.Digest, s.Size, s.Note, s.UploadedBy)
		if err != nil {
			return mapWriteErr(err)
		}

		if tag.RowsAffected() == 0 {
			return fmt.Errorf("%w: report is already signed", domain.ErrConflict)
		}

		for i, x := range s.Signatures {
			if _, err := tx.Exec(ctx, `
INSERT INTO report_signatures (report, position, user_id, name, signed_at) VALUES ($1::uuid, $2, $3::uuid, $4, $5)`,
				id, i, nullIfEmpty(x.UserID), x.Name, x.SignedAt); err != nil {
				return mapWriteErr(err)
			}
		}

		for name, f := range s.Fields {
			if !f.Signed {
				continue
			}

			if _, err := tx.Exec(ctx, `UPDATE report_signature_fields SET signed = true, signer_name = $3, signed_at = $4
WHERE report = $1::uuid AND name = $2`, id, name, f.SignerName, f.SignedAt); err != nil {
				return mapWriteErr(err)
			}
		}

		out, err = scanOne(tx.QueryRow(ctx, selectReports+` AND r.id = $1::uuid`, id), scanReport, "report", id)

		return err
	})

	return out, err
}

// Share replaces the users and groups the report with the UUID id is shared
// with.
func (r *ReportRepository) Share(ctx context.Context, id string, users, groups []string) (domain.Report, error) {
	var out domain.Report

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE reports SET shared_groups = $2::text[]
WHERE id = $1::uuid AND deleted_at IS NULL`, id, groupsArg(groups))
		if err != nil {
			return mapWriteErr(err)
		}

		if tag.RowsAffected() == 0 {
			return fmt.Errorf("%w: report %q", domain.ErrNotFound, id)
		}

		if _, err := tx.Exec(ctx, `
DELETE FROM report_shared_users WHERE report = $1::uuid AND user_id <> ALL ($2::uuid[])`, id, groupsArg(users)); err != nil {
			return mapWriteErr(err)
		}

		if _, err := tx.Exec(ctx, `
INSERT INTO report_shared_users (report, user_id) SELECT $1::uuid, unnest($2::uuid[]) ON CONFLICT DO NOTHING`,
			id, groupsArg(users)); err != nil {
			return mapWriteErr(err)
		}

		out, err = scanOne(tx.QueryRow(ctx, selectReports+` AND r.id = $1::uuid`, id), scanReport, "report", id)

		return err
	})

	return out, err
}
