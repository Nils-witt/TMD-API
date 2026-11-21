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

// MessageRepository implements usecase.MessageRepository.
type MessageRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.MessageRepository = (*MessageRepository)(nil)

// NewMessageRepository creates a MessageRepository.
func NewMessageRepository(pool *pgxpool.Pool) *MessageRepository {
	return &MessageRepository{pool: pool}
}

// selectMessages selects the active messages with their receivers as JSON:
// To before CC, each by name.
var selectMessages = `SELECT m.id::text, coalesce(m.scope::text, ''), m.sender_kind, coalesce(m.sender_function_id, ''),
       m.sender_function_name, m.sender_address, m.priority, m.subject, m.text, m.tags::text[], coalesce(m.transmission_way::text, ''),
       coalesce((SELECT w.name FROM transmission_ways w WHERE w.id = m.transmission_way), ''), m.origin,
       coalesce((SELECT jsonb_agg(jsonb_build_object(
                   'function', r.function, 'function_name', r.function_name, 'kind', r.kind,
                   'acknowledged_at', r.acknowledged_at, 'acknowledged_by', r.acknowledged_by)
                   ORDER BY r.kind DESC, lower(r.function_name), r.function)
                 FROM message_receivers r WHERE r.message = m.id), '[]'),
       coalesce((SELECT jsonb_agg(jsonb_build_object(
                   'id', f.id, 'filename', f.filename, 'content_type', f.content_type, 'digest', f.digest, 'size', f.size)
                   ORDER BY f.position)
                 FROM message_files f WHERE f.message = m.id), '[]'),
       EXISTS (SELECT 1 FROM inbound_emails e WHERE e.message = m.id AND e.deleted_at IS NULL), ` + metaColumns("m") + `
FROM messages m WHERE m.deleted_at IS NULL`

// receiverRow is a receiver as selectMessages aggregates it.
type receiverRow struct {
	Function       string     `json:"function"`
	FunctionName   string     `json:"function_name"`
	Kind           string     `json:"kind"`
	AcknowledgedAt *time.Time `json:"acknowledged_at"`
	AcknowledgedBy *string    `json:"acknowledged_by"`
}

// fileRow is an attachment as selectMessages aggregates it.
type fileRow struct {
	ID          string `json:"id"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	Digest      string `json:"digest"`
	Size        int64  `json:"size"`
}

func scanMessage(row pgx.Row) (domain.Message, error) {
	var m domain.Message
	var kind string
	var receivers, files []byte
	if err := row.Scan(append([]any{
		&m.ID, &m.ScopeID, &kind, &m.SenderFunctionID, &m.SenderFunctionName, &m.SenderAddress, &m.Priority,
		&m.Subject, &m.Text, &m.TagIDs, &m.TransmissionWayID, &m.TransmissionWayName, &m.Origin, &receivers,
		&files, &m.HasEmail,
	}, metaDest(&m.Meta)...)...); err != nil {
		return domain.Message{}, fmt.Errorf("scanning message: %w", err)
	}
	m.SenderKind = domain.MessageSenderKind(kind)
	var fileRows []fileRow
	if err := json.Unmarshal(files, &fileRows); err != nil {
		return domain.Message{}, fmt.Errorf("decoding the files of message %q: %w", m.ID, err)
	}
	m.Files = make([]domain.MessageFile, len(fileRows))
	for i, f := range fileRows {
		m.Files[i] = domain.MessageFile(f)
	}
	var rows []receiverRow
	if err := json.Unmarshal(receivers, &rows); err != nil {
		return domain.Message{}, fmt.Errorf("decoding the receivers of message %q: %w", m.ID, err)
	}
	m.Receivers = make([]domain.MessageReceiver, len(rows))
	for i, r := range rows {
		m.Receivers[i] = domain.MessageReceiver{
			FunctionID: r.Function, FunctionName: r.FunctionName, Kind: domain.MessageReceiverKind(r.Kind),
			AcknowledgedAt: r.AcknowledgedAt,
		}
		if r.AcknowledgedBy != nil {
			m.Receivers[i].AcknowledgedBy = *r.AcknowledgedBy
		}
	}
	if m.TagIDs == nil {
		m.TagIDs = []string{}
	}
	return m, nil
}

// List returns a page of the active messages matching f, newest first.
func (r *MessageRepository) List(ctx context.Context, f domain.MessageFilter) ([]domain.Message, error) {
	rows, err := r.pool.Query(ctx, selectMessages+`
  AND (($1 = '`+domain.MissionScopeGlobal+`' AND m.scope IS NULL) OR m.scope::text = $1)
  AND CASE $2
      WHEN 'inbox' THEN EXISTS (SELECT 1 FROM message_receivers r WHERE r.message = m.id AND r.function::text = $3)
      WHEN 'sent' THEN m.sender_function_id = $3
      ELSE true END
  AND ($4::uuid IS NULL OR $4::uuid = ANY (m.tags))
  AND (NOT $5 OR EXISTS (SELECT 1 FROM message_receivers r
       WHERE r.message = m.id AND r.function::text = $3 AND r.kind = 'to' AND r.acknowledged_at IS NULL))
  AND ($6::uuid IS NULL OR m.id < $6)
ORDER BY m.id DESC LIMIT $7`,
		f.Scope, string(f.Box), f.FunctionID, nullIfEmpty(f.TagID), f.Unacknowledged, nullIfEmpty(f.Before), f.Limit)
	return collect(rows, err, scanMessage, "messages")
}

// Get returns the active message with the UUID id.
func (r *MessageRepository) Get(ctx context.Context, id string) (domain.Message, error) {
	return scanOne(r.pool.QueryRow(ctx, selectMessages+` AND m.id = $1::uuid`, id), scanMessage, "message", id)
}

func (r *MessageRepository) get(ctx context.Context, tx pgx.Tx, id, suffix string) (domain.Message, error) {
	return scanOne(tx.QueryRow(ctx, selectMessages+` AND m.id = $1::uuid`+suffix, id), scanMessage, "message", id)
}

// Create inserts m with its receivers and files. The scope, if any, must be
// active.
func (r *MessageRepository) Create(ctx context.Context, m domain.Message) (domain.Message, error) {
	var out domain.Message
	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		if m.ScopeID != "" {
			if err := requireActive(ctx, tx, "scopes", "scope", m.ScopeID); err != nil {
				return err
			}
		}
		if m.TransmissionWayID != "" {
			if err := requireActive(ctx, tx, "transmission_ways", "transmission way", m.TransmissionWayID); err != nil {
				return err
			}
		}
		kind := m.SenderKind
		if kind == "" {
			kind = domain.MessageFromFunction
		}
		var id string
		if err := tx.QueryRow(ctx, `
INSERT INTO messages (scope, sender_kind, sender_function_id, sender_function_name, sender_address, priority,
    subject, text, tags, transmission_way, origin)
VALUES ($1::uuid, $2, $3, $4, $5, $6, $7, $8, $9::uuid[], $10::uuid, $11) RETURNING id::text`,
			nullIfEmpty(m.ScopeID), string(kind), nullIfEmpty(m.SenderFunctionID), m.SenderFunctionName, m.SenderAddress,
			m.Priority, m.Subject, m.Text, m.TagIDs, nullIfEmpty(m.TransmissionWayID), m.Origin).Scan(&id); err != nil {
			return mapWriteErr(err)
		}
		for i, f := range m.Files {
			if _, err := tx.Exec(ctx, `
INSERT INTO message_files (message, position, filename, content_type, digest, size) VALUES ($1::uuid, $2, $3, $4, $5, $6)`,
				id, i, f.Filename, f.ContentType, f.Digest, f.Size); err != nil {
				return mapWriteErr(err)
			}
		}
		for _, rc := range m.Receivers {
			if _, err := tx.Exec(ctx, `
INSERT INTO message_receivers (message, function, function_name, kind) VALUES ($1::uuid, $2::uuid, $3, $4)`,
				id, rc.FunctionID, rc.FunctionName, string(rc.Kind)); err != nil {
				return mapWriteErr(err)
			}
		}
		var err error
		out, err = r.get(ctx, tx, id, "")
		return err
	})
	return out, err
}

// UpdateTags changes the tags of the active message id as fn decides.
func (r *MessageRepository) UpdateTags(ctx context.Context, id string, fn func(*domain.Message) error) (domain.Message, error) {
	var out domain.Message
	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		m, err := r.get(ctx, tx, id, " FOR UPDATE OF m")
		if err != nil {
			return err
		}
		if err := fn(&m); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE messages SET tags = $2::uuid[] WHERE id = $1::uuid`, id, m.TagIDs); err != nil {
			return mapWriteErr(err)
		}
		out, err = r.get(ctx, tx, id, "")
		return err
	})
	return out, err
}

// Acknowledge records that username acknowledged the active message id for
// its To receiver functionID. It fails with domain.ErrConflict if that
// receiver acknowledged it already, and domain.ErrNotFound if it is none.
func (r *MessageRepository) Acknowledge(ctx context.Context, id, functionID, username string) (domain.Message, error) {
	var out domain.Message
	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		m, err := r.get(ctx, tx, id, "")
		if err != nil {
			return err
		}
		rc, ok := m.Receiver(functionID)
		switch {
		case !ok || rc.Kind != domain.MessageTo:
			return fmt.Errorf("%w: the function is no To receiver of message %q", domain.ErrNotFound, id)
		case rc.AcknowledgedAt != nil:
			return fmt.Errorf("%w: the function acknowledged the message already", domain.ErrConflict)
		}
		tag, err := tx.Exec(ctx, `
UPDATE message_receivers SET acknowledged_at = now(), acknowledged_by = $3
WHERE message = $1::uuid AND function::text = $2 AND kind = 'to' AND acknowledged_at IS NULL`, id, functionID, username)
		if err != nil {
			return mapWriteErr(err)
		}
		if tag.RowsAffected() == 0 {
			return fmt.Errorf("%w: the function acknowledged the message already", domain.ErrConflict)
		}
		out, err = r.get(ctx, tx, id, "")
		return err
	})
	return out, err
}
