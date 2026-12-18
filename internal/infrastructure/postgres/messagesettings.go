package postgres

import (
	"context"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// MessageSettingsRepository implements usecase.MessageSettingsRepository.
type MessageSettingsRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.MessageSettingsRepository = (*MessageSettingsRepository)(nil)

// NewMessageSettingsRepository creates a MessageSettingsRepository.
func NewMessageSettingsRepository(pool *pgxpool.Pool) *MessageSettingsRepository {
	return &MessageSettingsRepository{pool: pool}
}

var selectMessageSettings = `SELECT s.priority_labels, s.global_chat_enabled, ` + metaColumns("s") +
	` FROM message_settings s WHERE s.deleted_at IS NULL`

// getMessageSettings returns the active row; without one (the migration
// creates it) the defaults.
func getMessageSettings(ctx context.Context, q rowQuerier, suffix string) (domain.MessageSettings, error) {
	var m domain.MessageSettings

	err := q.QueryRow(ctx, selectMessageSettings+suffix).Scan(append([]any{&m.PriorityLabels, &m.GlobalChatEnabled}, metaDest(&m.Meta)...)...)
	if notFound(err) {
		return domain.MessageSettings{PriorityLabels: slices.Clone(domain.DefaultMessagePriorityLabels)}, nil
	}

	if err != nil {
		return domain.MessageSettings{}, fmt.Errorf("selecting message settings: %w", err)
	}

	return m, nil
}

// Get returns the message settings.
func (r *MessageSettingsRepository) Get(ctx context.Context) (domain.MessageSettings, error) {
	return getMessageSettings(ctx, r.pool, "")
}

// Update changes the message settings as fn decides.
//
//nolint:dupl // the same singleton upsert as MapSettingsRepository.Update, for another table
func (r *MessageSettingsRepository) Update(ctx context.Context, fn func(*domain.MessageSettings) error) (domain.MessageSettings, error) {
	var out domain.MessageSettings

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		m, err := getMessageSettings(ctx, tx, " FOR UPDATE")
		if err != nil {
			return err
		}

		if err := fn(&m); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `INSERT INTO message_settings (priority_labels, global_chat_enabled) VALUES ($1, $2)
ON CONFLICT ((true)) WHERE deleted_at IS NULL
DO UPDATE SET priority_labels = EXCLUDED.priority_labels, global_chat_enabled = EXCLUDED.global_chat_enabled`,
			m.PriorityLabels, m.GlobalChatEnabled); err != nil {
			return mapWriteErr(err)
		}

		out, err = getMessageSettings(ctx, tx, "")

		return err
	})

	return out, err
}
