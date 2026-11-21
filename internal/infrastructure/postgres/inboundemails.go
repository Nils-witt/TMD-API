package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// InboundEmailRepository implements usecase.InboundEmailRepository.
type InboundEmailRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.InboundEmailRepository = (*InboundEmailRepository)(nil)

// NewInboundEmailRepository creates an InboundEmailRepository.
func NewInboundEmailRepository(pool *pgxpool.Pool) *InboundEmailRepository {
	return &InboundEmailRepository{pool: pool}
}

var selectInboundEmails = `SELECT e.id::text, e.account::text, e.message_id_header, e.from_address, e.from_name,
       e.to_addresses, e.cc_addresses, e.subject, e.sent_at, coalesce(e.raw_digest, ''), e.size, e.status, e.reason,
       e.imap_uid, e.imap_uidvalidity, coalesce(e.message::text, ''), ` + metaColumns("e") + `
FROM inbound_emails e WHERE e.deleted_at IS NULL`

func scanInboundEmail(row pgx.Row) (domain.InboundEmail, error) {
	var e domain.InboundEmail
	var status string
	var uid, validity int64
	if err := row.Scan(append([]any{
		&e.ID, &e.AccountID, &e.MessageIDHeader, &e.FromAddress, &e.FromName, &e.To, &e.Cc, &e.Subject, &e.SentAt,
		&e.RawDigest, &e.Size, &status, &e.Reason, &uid, &validity, &e.MessageID,
	}, metaDest(&e.Meta)...)...); err != nil {
		return domain.InboundEmail{}, fmt.Errorf("scanning inbound email: %w", err)
	}
	e.Status = domain.InboundEmailStatus(status)
	e.UID, e.UIDValidity = uint32(uid), uint32(validity) //nolint:gosec // stored from uint32 values
	if e.To == nil {
		e.To = []string{}
	}
	if e.Cc == nil {
		e.Cc = []string{}
	}
	return e, nil
}

// List returns a page of the account's mails, newest first.
func (r *InboundEmailRepository) List(ctx context.Context, f domain.InboundEmailFilter) ([]domain.InboundEmail, error) {
	rows, err := r.pool.Query(ctx, selectInboundEmails+`
  AND e.account = $1::uuid AND ($2 = '' OR e.status = $2) AND ($3::uuid IS NULL OR e.id < $3)
ORDER BY e.id DESC LIMIT $4`, f.AccountID, string(f.Status), nullIfEmpty(f.Before), f.Limit)
	return collect(rows, err, scanInboundEmail, "inbound emails")
}

// Get returns the active mail with the UUID id.
func (r *InboundEmailRepository) Get(ctx context.Context, id string) (domain.InboundEmail, error) {
	return scanOne(r.pool.QueryRow(ctx, selectInboundEmails+` AND e.id = $1::uuid`, id), scanInboundEmail, "inbound email", id)
}

// FindByUID returns the mail logged for the account's folder generation and
// UID.
func (r *InboundEmailRepository) FindByUID(ctx context.Context, accountID string, uidValidity, uid uint32) (domain.InboundEmail, bool, error) {
	e, err := scanInboundEmail(r.pool.QueryRow(ctx, selectInboundEmails+`
  AND e.account = $1::uuid AND e.imap_uidvalidity = $2 AND e.imap_uid = $3`, accountID, int64(uidValidity), int64(uid)))
	if notFound(err) {
		return domain.InboundEmail{}, false, nil
	}
	if err != nil {
		return domain.InboundEmail{}, false, fmt.Errorf("finding inbound email: %w", err)
	}
	return e, true, nil
}

// ByMessage returns the mail the message id was imported from.
func (r *InboundEmailRepository) ByMessage(ctx context.Context, messageID string) (domain.InboundEmail, error) {
	return scanOne(r.pool.QueryRow(ctx, selectInboundEmails+` AND e.message = $1::uuid ORDER BY e.id LIMIT 1`, messageID),
		scanInboundEmail, "inbound email of message", messageID)
}

// Create inserts e.
func (r *InboundEmailRepository) Create(ctx context.Context, e domain.InboundEmail) (domain.InboundEmail, error) {
	var out domain.InboundEmail
	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		var id string
		if err := tx.QueryRow(ctx, `
INSERT INTO inbound_emails (account, message_id_header, from_address, from_name, to_addresses, cc_addresses, subject,
    sent_at, raw_digest, size, status, reason, imap_uid, imap_uidvalidity, message)
VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15::uuid) RETURNING id::text`,
			e.AccountID, e.MessageIDHeader, e.FromAddress, e.FromName, nonNilStrings(e.To), nonNilStrings(e.Cc), e.Subject,
			e.SentAt, nullIfEmpty(e.RawDigest), e.Size, string(e.Status), e.Reason, int64(e.UID), int64(e.UIDValidity),
			nullIfEmpty(e.MessageID)).Scan(&id); err != nil {
			return mapWriteErr(err)
		}
		var err error
		out, err = scanOne(tx.QueryRow(ctx, selectInboundEmails+` AND e.id = $1::uuid`, id), scanInboundEmail, "inbound email", id)
		return err
	})
	return out, err
}

// Update changes the parsed fields and the outcome of the mail id as fn
// decides.
func (r *InboundEmailRepository) Update(ctx context.Context, id string, fn func(*domain.InboundEmail) error) (domain.InboundEmail, error) {
	var out domain.InboundEmail
	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		e, err := scanOne(tx.QueryRow(ctx, selectInboundEmails+` AND e.id = $1::uuid FOR UPDATE OF e`, id), scanInboundEmail, "inbound email", id)
		if err != nil {
			return err
		}
		if err := fn(&e); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
UPDATE inbound_emails SET message_id_header = $2, from_address = $3, from_name = $4, to_addresses = $5,
    cc_addresses = $6, subject = $7, sent_at = $8, status = $9, reason = $10, message = $11::uuid
WHERE id = $1::uuid`, id, e.MessageIDHeader, e.FromAddress, e.FromName, nonNilStrings(e.To), nonNilStrings(e.Cc),
			e.Subject, e.SentAt, string(e.Status), e.Reason, nullIfEmpty(e.MessageID)); err != nil {
			return mapWriteErr(err)
		}
		out, err = scanOne(tx.QueryRow(ctx, selectInboundEmails+` AND e.id = $1::uuid`, id), scanInboundEmail, "inbound email", id)
		return err
	})
	return out, err
}

func nonNilStrings(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
