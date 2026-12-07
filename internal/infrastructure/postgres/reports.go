package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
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

// signatureJSON is a stored signature (reports.signatures).
type signatureJSON struct {
	UserID   *string   `json:"user_id"`
	Name     string    `json:"name"`
	SignedAt time.Time `json:"signed_at"`
}

var selectReports = `SELECT r.id::text, r.mission::text, r.template::text, r.pdf_digest, r.pdf_size, r.data,
       r.signed_digest, r.signed_size, r.signatures, r.signed_note, r.signed_by, r.signed_at,
       r.shared_users::text[], r.shared_groups, ` + metaColumns("r") + `
FROM reports r WHERE r.deleted_at IS NULL`

func scanReport(row pgx.Row) (domain.Report, error) {
	var (
		r          domain.Report
		digest     *string
		size       *int64
		signatures []byte
		note, by   *string
		at         *time.Time
	)

	dest := []any{
		&r.ID, &r.MissionID, &r.TemplateID, &r.PDFDigest, &r.PDFSize, &r.Data,
		&digest, &size, &signatures, &note, &by, &at, &r.SharedUsers, &r.SharedGroups,
	}
	if err := row.Scan(append(dest, metaDest(&r.Meta)...)...); err != nil {
		return domain.Report{}, fmt.Errorf("scanning report: %w", err)
	}

	if digest == nil {
		return r, nil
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
	var signedBy *string

	if f.Viewer.UserID != "" {
		b, err := json.Marshal([]map[string]string{{"user_id": f.Viewer.UserID}})
		if err != nil {
			return nil, fmt.Errorf("encoding signer filter: %w", err)
		}

		s := string(b)
		signedBy = &s
	}

	rows, err := r.pool.Query(ctx, selectReports+`
  AND ($1::uuid IS NULL OR r.mission = $1)
  AND ($2::boolean IS NULL OR (r.signed_digest IS NOT NULL) = $2)
  AND ($3 OR r.created_by = $4 OR ($5::jsonb IS NOT NULL AND r.signatures @> $5::jsonb)
       OR ($8::uuid IS NOT NULL AND r.shared_users @> ARRAY[$8::uuid]) OR r.shared_groups && $9::text[])
  AND ($6::uuid IS NULL OR r.id < $6)
ORDER BY r.id DESC LIMIT $7`,
		nullIfEmpty(f.MissionID), f.Signed, f.Viewer.IsAdmin, f.Viewer.Username, signedBy, nullIfEmpty(f.Before), f.Limit,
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

		var id string
		if err := tx.QueryRow(ctx, `INSERT INTO reports (mission, template, pdf_digest, pdf_size, data)
VALUES ($1::uuid, $2::uuid, $3, $4, $5) RETURNING id::text`,
			rep.MissionID, rep.TemplateID, rep.PDFDigest, rep.PDFSize, rep.Data).Scan(&id); err != nil {
			return mapWriteErr(err)
		}

		var err error

		out, err = scanOne(tx.QueryRow(ctx, selectReports+` AND r.id = $1::uuid`, id), scanReport, "report", id)

		return err
	})

	return out, err
}

// Sign stores s as the signed report of the report with the UUID id once check
// approved it.
func (r *ReportRepository) Sign(ctx context.Context, id string, s domain.ReportSigning, check func(domain.Report) error) (domain.Report, error) {
	sigs := make([]signatureJSON, len(s.Signatures))
	for i, x := range s.Signatures {
		sigs[i] = signatureJSON{UserID: nullIfEmpty(x.UserID), Name: x.Name, SignedAt: x.SignedAt}
	}

	signatures, err := json.Marshal(sigs)
	if err != nil {
		return domain.Report{}, fmt.Errorf("encoding signatures: %w", err)
	}

	var out domain.Report

	err = writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		rep, err := scanOne(tx.QueryRow(ctx, selectReports+` AND r.id = $1::uuid FOR UPDATE`, id), scanReport, "report", id)
		if err != nil {
			return err
		}

		if err := check(rep); err != nil {
			return err
		}

		tag, err := tx.Exec(ctx, `UPDATE reports SET signed_digest = $2, signed_size = $3, signatures = $4,
    signed_note = $5, signed_by = $6, signed_at = now()
WHERE id = $1::uuid AND signed_digest IS NULL`, id, s.Digest, s.Size, signatures, s.Note, s.UploadedBy)
		if err != nil {
			return mapWriteErr(err)
		}

		if tag.RowsAffected() == 0 {
			return fmt.Errorf("%w: report is already signed", domain.ErrConflict)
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
		tag, err := tx.Exec(ctx, `UPDATE reports SET shared_users = $2::uuid[], shared_groups = $3::text[]
WHERE id = $1::uuid AND deleted_at IS NULL`, id, groupsArg(users), groupsArg(groups))
		if err != nil {
			return mapWriteErr(err)
		}

		if tag.RowsAffected() == 0 {
			return fmt.Errorf("%w: report %q", domain.ErrNotFound, id)
		}

		out, err = scanOne(tx.QueryRow(ctx, selectReports+` AND r.id = $1::uuid`, id), scanReport, "report", id)

		return err
	})

	return out, err
}
