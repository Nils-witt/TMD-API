package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// MessageTagRepository implements usecase.MessageTagRepository.
type MessageTagRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.MessageTagRepository = (*MessageTagRepository)(nil)

// NewMessageTagRepository creates a MessageTagRepository.
func NewMessageTagRepository(pool *pgxpool.Pool) *MessageTagRepository {
	return &MessageTagRepository{pool: pool}
}

var selectMessageTags = `SELECT t.id::text, t.name, t.color, t.global, coalesce(t.scope::text, ''), t.deleted_at IS NOT NULL, ` +
	metaColumns("t") + ` FROM message_tags t`

func scanMessageTag(row pgx.Row) (domain.MessageTag, error) {
	var t domain.MessageTag
	if err := row.Scan(append([]any{&t.ID, &t.Name, &t.Color, &t.Global, &t.ScopeID, &t.Deleted},
		metaDest(&t.Meta)...)...); err != nil {
		return domain.MessageTag{}, fmt.Errorf("scanning message tag: %w", err)
	}
	return t, nil
}

// List returns the global tags and those of the scope (a scope's ID or
// domain.MissionScopeGlobal), global first, each by name; deleted ones too
// with includeDeleted.
func (r *MessageTagRepository) List(ctx context.Context, scope string, includeDeleted bool) ([]domain.MessageTag, error) {
	rows, err := r.pool.Query(ctx, selectMessageTags+`
WHERE ($2 OR t.deleted_at IS NULL)
  AND (t.global OR ($1 = '`+domain.MissionScopeGlobal+`' AND t.scope IS NULL) OR t.scope::text = $1)
ORDER BY t.global DESC, lower(t.name), t.id`, scope, includeDeleted)
	return collect(rows, err, scanMessageTag, "message tags")
}

// Get returns the active tag with the UUID id.
func (r *MessageTagRepository) Get(ctx context.Context, id string) (domain.MessageTag, error) {
	return scanOne(r.pool.QueryRow(ctx, selectMessageTags+` WHERE t.deleted_at IS NULL AND t.id = $1::uuid`, id),
		scanMessageTag, "message tag", id)
}

// Create inserts t; its scope, if any, must be active.
func (r *MessageTagRepository) Create(ctx context.Context, t domain.MessageTag) (domain.MessageTag, error) {
	var out domain.MessageTag
	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		if t.ScopeID != "" {
			if err := requireActive(ctx, tx, "scopes", "scope", t.ScopeID); err != nil {
				return err
			}
		}
		var id string
		if err := tx.QueryRow(ctx, `INSERT INTO message_tags (name, color, global, scope) VALUES ($1, $2, $3, $4::uuid) RETURNING id::text`,
			t.Name, t.Color, t.Global, nullIfEmpty(t.ScopeID)).Scan(&id); err != nil {
			return mapWriteErr(err)
		}
		var err error
		out, err = scanOne(tx.QueryRow(ctx, selectMessageTags+` WHERE t.id = $1::uuid`, id), scanMessageTag, "message tag", id)
		return err
	})
	return out, err
}

// Update changes the name and color of the active tag id as fn decides.
func (r *MessageTagRepository) Update(ctx context.Context, id string, fn func(*domain.MessageTag) error) (domain.MessageTag, error) {
	var out domain.MessageTag
	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		t, err := scanOne(tx.QueryRow(ctx, selectMessageTags+` WHERE t.deleted_at IS NULL AND t.id = $1::uuid FOR UPDATE`, id),
			scanMessageTag, "message tag", id)
		if err != nil {
			return err
		}
		if err := fn(&t); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE message_tags SET name = $2, color = $3 WHERE id = $1::uuid`, id, t.Name, t.Color); err != nil {
			return mapWriteErr(err)
		}
		out, err = scanOne(tx.QueryRow(ctx, selectMessageTags+` WHERE t.id = $1::uuid`, id), scanMessageTag, "message tag", id)
		return err
	})
	return out, err
}

// Delete soft-deletes the active tag id if check allows it; messages keep it.
func (r *MessageTagRepository) Delete(ctx context.Context, id string, check func(domain.MessageTag) error) error {
	return writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		t, err := scanOne(tx.QueryRow(ctx, selectMessageTags+` WHERE t.deleted_at IS NULL AND t.id = $1::uuid FOR UPDATE`, id),
			scanMessageTag, "message tag", id)
		if err != nil {
			return err
		}
		if err := check(t); err != nil {
			return err
		}
		return softDelete(ctx, tx, "message_tags", id)
	})
}
