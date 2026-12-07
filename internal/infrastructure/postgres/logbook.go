package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// LogbookRepository implements usecase.LogbookRepository. Revoked entries
// and files are soft-deleted; entries and files of deleted missions are
// invisible.
type LogbookRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.LogbookRepository = (*LogbookRepository)(nil)

// NewLogbookRepository creates a LogbookRepository.
func NewLogbookRepository(pool *pgxpool.Pool) *LogbookRepository {
	return &LogbookRepository{pool: pool}
}

// selectEntries selects entries e (revoked included) of active missions.
const selectEntries = `
SELECT e.id::text, e.mission::text, coalesce(e.type_id::text, ''), e.text, e.sender, e.receiver,
       e.deleted_at, coalesce(e.revoke_reason, ''), coalesce(e.revoked_by, ''),
       e.created_at, e.created_by, e.updated_at, e.updated_by
FROM log_entries e JOIN missions m ON m.id = e.mission AND m.deleted_at IS NULL
WHERE TRUE`

// selectFiles selects files f (revoked included) of active missions.
const selectFiles = `
SELECT f.id::text, f.mission::text, f.entry::text, f.name, f.content_text, f.type::text,
       f.media_type, f.size, f.digest,
       f.deleted_at, coalesce(f.revoke_reason, ''), coalesce(f.revoked_by, ''),
       f.pinned_at, coalesce(f.pinned_by, ''),
       f.created_at, f.created_by, f.updated_at, f.updated_by
FROM log_files f JOIN missions m ON m.id = f.mission AND m.deleted_at IS NULL
WHERE TRUE`

func revocationOf(at *time.Time, reason, by string) *domain.Revocation {
	if at == nil {
		return nil
	}

	return &domain.Revocation{At: *at, Reason: reason, By: by}
}

func scanEntry(row pgx.Row) (domain.LogEntry, error) {
	var (
		e          domain.LogEntry
		revokedAt  *time.Time
		reason, by string
	)

	dest := []any{&e.ID, &e.MissionID, &e.TypeID, &e.Text, &e.Sender, &e.Receiver, &revokedAt, &reason, &by}
	if err := row.Scan(append(dest, metaDest(&e.Meta)...)...); err != nil {
		return domain.LogEntry{}, fmt.Errorf("scanning log entry: %w", err)
	}

	e.Revoked = revocationOf(revokedAt, reason, by)

	return e, nil
}

func scanFile(row pgx.Row) (domain.LogFile, error) {
	var (
		f          domain.LogFile
		revokedAt  *time.Time
		reason, by string
		pinnedAt   *time.Time
		pinnedBy   string
	)

	dest := []any{
		&f.ID, &f.MissionID, &f.EntryID, &f.Name, &f.ContentText, &f.TypeID,
		&f.MediaType, &f.Size, &f.Digest, &revokedAt, &reason, &by, &pinnedAt, &pinnedBy,
	}
	if err := row.Scan(append(dest, metaDest(&f.Meta)...)...); err != nil {
		return domain.LogFile{}, fmt.Errorf("scanning log file: %w", err)
	}

	f.Revoked = revocationOf(revokedAt, reason, by)
	if pinnedAt != nil {
		f.Pinned = &domain.Pin{At: *pinnedAt, By: pinnedBy}
	}

	return f, nil
}

// CreateEntry inserts e and its files after guard approved the mission. The
// logbook type and file types must be active.
func (r *LogbookRepository) CreateEntry(ctx context.Context, e domain.LogEntry, files []domain.LogFile, guard usecase.MissionGuard) (domain.LogEntry, []domain.LogFile, error) {
	var (
		outEntry domain.LogEntry
		outFiles []domain.LogFile
	)

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		if err := lockMission(ctx, tx, e.MissionID, guard); err != nil {
			return err
		}

		if e.TypeID != "" {
			if err := requireActive(ctx, tx, "logbook_types", "type_id", e.TypeID); err != nil {
				return err
			}
		}

		var entryID string
		if err := tx.QueryRow(ctx, `
INSERT INTO log_entries (mission, type_id, text, sender, receiver)
VALUES ($1::uuid, $2::uuid, $3, $4, $5) RETURNING id::text`,
			e.MissionID, nullIfEmpty(e.TypeID), e.Text, e.Sender, e.Receiver).Scan(&entryID); err != nil {
			return mapWriteErr(err)
		}

		checked := map[string]bool{}
		for _, f := range files {
			if !checked[f.TypeID] {
				if err := requireActive(ctx, tx, "file_types", "file type", f.TypeID); err != nil {
					return err
				}

				checked[f.TypeID] = true
			}

			if _, err := tx.Exec(ctx, `
INSERT INTO log_files (mission, entry, name, content_text, type, media_type, size, digest)
VALUES ($1::uuid, $2::uuid, $3, $4, $5::uuid, $6, $7, $8)`,
				e.MissionID, entryID, f.Name, f.ContentText, f.TypeID, f.MediaType, f.Size, f.Digest); err != nil {
				return mapWriteErr(err)
			}
		}

		var err error
		if outEntry, err = scanOne(tx.QueryRow(ctx, selectEntries+` AND e.id = $1::uuid`, entryID), scanEntry, "log entry", entryID); err != nil {
			return err
		}

		rows, err := tx.Query(ctx, selectFiles+` AND f.entry = $1::uuid ORDER BY f.id`, entryID)
		outFiles, err = collect(rows, err, scanFile, "log files")

		return err
	})
	if err != nil {
		return domain.LogEntry{}, nil, err
	}

	return outEntry, outFiles, nil
}

// GetEntry returns the active entry with the UUID id.
func (r *LogbookRepository) GetEntry(ctx context.Context, id string) (domain.LogEntry, error) {
	return scanOne(r.pool.QueryRow(ctx, selectEntries+` AND e.deleted_at IS NULL AND e.id = $1::uuid`, id), scanEntry, "log entry", id)
}

// ListEntries returns a page of the mission's entries, newest first.
func (r *LogbookRepository) ListEntries(ctx context.Context, f domain.LogFilter) ([]domain.LogEntry, error) {
	rows, err := r.pool.Query(ctx, selectEntries+`
  AND e.mission = $1::uuid
  AND ($2 OR e.deleted_at IS NULL)
  AND ($3::uuid IS NULL OR e.id < $3)
ORDER BY e.id DESC LIMIT $4`, f.MissionID, f.IncludeRevoked, nullIfEmpty(f.Before), f.Limit)

	return collect(rows, err, scanEntry, "log entries")
}

// RevokeEntry revokes the active entry with the UUID id and its active files
// after guard approved the mission.
func (r *LogbookRepository) RevokeEntry(ctx context.Context, id string, rev domain.Revocation, guard usecase.MissionGuard) (domain.LogEntry, error) {
	var out domain.LogEntry

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		e, err := scanOne(tx.QueryRow(ctx, selectEntries+` AND e.deleted_at IS NULL AND e.id = $1::uuid`, id), scanEntry, "log entry", id)
		if err != nil {
			return err
		}

		if err := lockMission(ctx, tx, e.MissionID, guard); err != nil {
			return err
		}

		tag, err := tx.Exec(ctx, `
UPDATE log_entries SET revoke_reason = $2, revoked_by = $3, deleted_at = now()
WHERE id = $1::uuid AND deleted_at IS NULL`, id, rev.Reason, rev.By)
		if err != nil {
			return mapWriteErr(err)
		}

		if tag.RowsAffected() == 0 { // revoked concurrently
			return fmt.Errorf("%w: log entry %q", domain.ErrNotFound, id)
		}

		if _, err := tx.Exec(ctx, `
UPDATE log_files SET revoke_reason = $2, revoked_by = $3, deleted_at = now()
WHERE entry = $1::uuid AND deleted_at IS NULL`, id, rev.Reason, rev.By); err != nil {
			return mapWriteErr(err)
		}

		out, err = scanOne(tx.QueryRow(ctx, selectEntries+` AND e.id = $1::uuid`, id), scanEntry, "log entry", id)

		return err
	})

	return out, err
}

// GetFile returns the active file with the UUID id.
func (r *LogbookRepository) GetFile(ctx context.Context, id string) (domain.LogFile, error) {
	return scanOne(r.pool.QueryRow(ctx, selectFiles+` AND f.deleted_at IS NULL AND f.id = $1::uuid`, id), scanFile, "log file", id)
}

// ListFiles returns a page of the mission's (or entry's) files, newest first.
func (r *LogbookRepository) ListFiles(ctx context.Context, f domain.LogFilter) ([]domain.LogFile, error) {
	rows, err := r.pool.Query(ctx, selectFiles+`
  AND f.mission = $1::uuid
  AND ($2::uuid IS NULL OR f.entry = $2)
  AND ($3 OR f.deleted_at IS NULL)
  AND ($4::uuid IS NULL OR f.id < $4)
ORDER BY f.id DESC LIMIT $5`, f.MissionID, nullIfEmpty(f.EntryID), f.IncludeRevoked, nullIfEmpty(f.Before), f.Limit)

	return collect(rows, err, scanFile, "log files")
}

// RevokeFile revokes the active file with the UUID id after guard approved
// the mission.
func (r *LogbookRepository) RevokeFile(ctx context.Context, id string, rev domain.Revocation, guard usecase.MissionGuard) (domain.LogFile, error) {
	var out domain.LogFile

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		f, err := scanOne(tx.QueryRow(ctx, selectFiles+` AND f.deleted_at IS NULL AND f.id = $1::uuid`, id), scanFile, "log file", id)
		if err != nil {
			return err
		}

		if err := lockMission(ctx, tx, f.MissionID, guard); err != nil {
			return err
		}

		tag, err := tx.Exec(ctx, `
UPDATE log_files SET revoke_reason = $2, revoked_by = $3, deleted_at = now()
WHERE id = $1::uuid AND deleted_at IS NULL`, id, rev.Reason, rev.By)
		if err != nil {
			return mapWriteErr(err)
		}

		if tag.RowsAffected() == 0 { // revoked concurrently
			return fmt.Errorf("%w: log file %q", domain.ErrNotFound, id)
		}

		out, err = scanOne(tx.QueryRow(ctx, selectFiles+` AND f.id = $1::uuid`, id), scanFile, "log file", id)

		return err
	})

	return out, err
}

// PinFile pins (by set) or unpins (by empty) the active file with the UUID id
// after guard approved the mission. Pinning a pinned file keeps its pin.
func (r *LogbookRepository) PinFile(ctx context.Context, id, by string, guard usecase.MissionGuard) (domain.LogFile, error) {
	var out domain.LogFile

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		f, err := scanOne(tx.QueryRow(ctx, selectFiles+` AND f.deleted_at IS NULL AND f.id = $1::uuid`, id), scanFile, "log file", id)
		if err != nil {
			return err
		}

		if err := lockMission(ctx, tx, f.MissionID, guard); err != nil {
			return err
		}
		// An unchanged pin is no update, so it is neither audited nor announced.
		tag, err := tx.Exec(ctx, `
UPDATE log_files
SET pinned_at = CASE WHEN $2 = '' THEN NULL ELSE now() END, pinned_by = nullif($2, '')
WHERE id = $1::uuid AND deleted_at IS NULL AND (pinned_by IS NULL) <> ($2 = '')`, id, by)
		if err != nil {
			return mapWriteErr(err)
		}

		if tag.RowsAffected() == 0 {
			if f.Pinned == nil && by == "" || f.Pinned != nil && by != "" {
				out = f
				return nil
			}

			return fmt.Errorf("%w: log file %q", domain.ErrNotFound, id) // revoked concurrently
		}

		out, err = scanOne(tx.QueryRow(ctx, selectFiles+` AND f.id = $1::uuid`, id), scanFile, "log file", id)

		return err
	})

	return out, err
}
