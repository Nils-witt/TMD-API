package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/usecase"
)

const tableScreens = string(domain.EntityScreens)

// ScreenRepository implements usecase.ScreenRepository.
type ScreenRepository struct {
	pool *pgxpool.Pool
	// audited is false at a cache, whose audit log is the cloud's.
	audited bool
}

var _ usecase.ScreenRepository = (*ScreenRepository)(nil)

// NewScreenRepository creates a ScreenRepository. audited records the changes
// of links in the audit log.
func NewScreenRepository(pool *pgxpool.Pool, audited bool) *ScreenRepository {
	return &ScreenRepository{pool: pool, audited: audited}
}

const selectScreens = `
SELECT s.id::text, s.name, s.user_agent, s.created_at, s.last_seen, s.linked_at, s.expires_at,
       coalesce((SELECT u.username FROM users u WHERE u.id = s.linked_by), ''),
       coalesce(s.scope::text, ''), coalesce((SELECT c.name FROM scopes c WHERE c.id = s.scope), '` + domain.GlobalScopeName + `'),
       coalesce(s.uhs::text, ''), s.patients, s.messages, s.state,
       coalesce(m.username, ''), CASE WHEN m.disabled OR m.deleted_at IS NOT NULL THEN '' ELSE coalesce(m.directory_id, '') END
FROM screens s LEFT JOIN users m ON m.id = s.map_by`

func scanScreen(row pgx.Row) (domain.Screen, error) {
	var (
		s                   domain.Screen
		l                   domain.ScreenLink
		linkedAt, expiresAt *time.Time
	)
	if err := row.Scan(&s.ID, &s.Name, &s.UserAgent, &s.CreatedAt, &s.LastSeen, &linkedAt, &expiresAt,
		&l.LinkedBy, &l.ScopeID, &l.ScopeName, &l.UHSID, &l.Patients, &l.Messages, &l.State,
		&l.MapSender, &l.MapSenderSubject); err != nil {
		return domain.Screen{}, fmt.Errorf("scanning screen: %w", err)
	}

	// A stored null is no layout, but encoding/json keeps it as one.
	if string(l.State.Layout) == "null" {
		l.State.Layout = nil
	}

	if linkedAt != nil && expiresAt != nil {
		l.LinkedAt, l.ExpiresAt = *linkedAt, *expiresAt
		s.Link = &l
	}

	return s, nil
}

// Register stores a new screen.
func (r *ScreenRepository) Register(ctx context.Context, reg usecase.ScreenRegistration, maxUnlinked int) (domain.Screen, error) {
	var out domain.Screen

	err := pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		var id string

		err := tx.QueryRow(ctx, `
INSERT INTO screens (name, credential_hash, user_agent)
SELECT $1, $2, $3 WHERE (SELECT count(*) FROM screens WHERE linked_at IS NULL) < $4
RETURNING id::text`, reg.Name, reg.CredentialHash[:], reg.UserAgent, maxUnlinked).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return domain.ErrTooManyScreens
		}

		if err != nil {
			return mapWriteErr(err)
		}

		if out, err = getScreen(ctx, tx, id, ""); err != nil {
			return err
		}

		return NotifyChanges(ctx, tx, []string{tableScreens})
	})
	if err != nil {
		return domain.Screen{}, fmt.Errorf("creating screen: %w", err)
	}

	return out, nil
}

func getScreen(ctx context.Context, tx pgx.Tx, id, suffix string) (domain.Screen, error) {
	return scanOne(tx.QueryRow(ctx, selectScreens+` WHERE s.id = $1::uuid`+suffix, id), scanScreen, "screen", id)
}

// ByCredential finds the screen with the hash of a credential.
func (r *ScreenRepository) ByCredential(ctx context.Context, hash [32]byte) (domain.Screen, error) {
	return scanOne(r.pool.QueryRow(ctx, selectScreens+` WHERE s.credential_hash = $1`, hash[:]), scanScreen, "screen", "")
}

// List returns the screens without a link and those of a scope.
func (r *ScreenRepository) List(ctx context.Context, scopeID string, now time.Time) ([]domain.Screen, error) {
	rows, err := r.pool.Query(ctx, selectScreens+`
WHERE s.linked_at IS NULL OR s.expires_at <= $2 OR s.scope IS NOT DISTINCT FROM $1::uuid
ORDER BY s.name`, nullIfEmpty(scopeID), now)

	return collect(rows, err, scanScreen, "screens")
}

// Update changes the link of a screen.
func (r *ScreenRepository) Update(
	ctx context.Context,
	id string,
	now time.Time,
	change func(*domain.ScreenLink) (*domain.ScreenLink, error),
) (domain.Screen, error) {
	var out domain.Screen

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		stored, err := getScreen(ctx, tx, id, ` FOR UPDATE OF s`)
		if err != nil {
			return err
		}

		before := stored.Current(now)

		var link *domain.ScreenLink

		if before.Link != nil {
			// A copy, so that before keeps the old values for the audit log.
			l := *before.Link
			link = &l
		}

		if link, err = change(link); err != nil {
			return err
		}

		if err := storeScreenLink(ctx, tx, id, link); err != nil {
			return err
		}

		if out, err = getScreen(ctx, tx, id, ""); err != nil {
			return err
		}

		if !r.audited {
			return NotifyChanges(ctx, tx, []string{tableScreens})
		}

		return auditScreen(ctx, tx, before, out)
	})
	if err != nil {
		return domain.Screen{}, err
	}

	return out, nil
}

func storeScreenLink(ctx context.Context, tx pgx.Tx, id string, l *domain.ScreenLink) error {
	if l == nil {
		_, err := tx.Exec(ctx, `
UPDATE screens SET `+clearScreenLink+` WHERE id = $1::uuid`, id)
		if err != nil {
			return fmt.Errorf("clearing the link: %w", err)
		}

		return nil
	}

	_, err := tx.Exec(ctx, `
UPDATE screens SET linked_at = $2, expires_at = $3, linked_by = `+userIDOf("$4")+`, scope = $5::uuid, uhs = $6::uuid,
       patients = $7, messages = $8, state = $9, map_by = `+userIDOf("$10")+`
WHERE id = $1::uuid`, id, l.LinkedAt, l.ExpiresAt, l.LinkedBy, nullIfEmpty(l.ScopeID), nullIfEmpty(l.UHSID),
		l.Patients, l.Messages, l.State, l.MapSender)
	if err != nil {
		return fmt.Errorf("storing the link: %w", mapWriteErr(err))
	}

	return nil
}

// clearScreenLink sets the columns of a link to those of a screen without
// one.
const clearScreenLink = `linked_at = NULL, expires_at = NULL, linked_by = NULL, scope = NULL, uhs = NULL,
       patients = false, messages = false, state = '{}', map_by = NULL`

// auditScreen records how the link changed. The entry announces the change
// too. Sending the same again changes nothing and leaves no entry.
func auditScreen(ctx context.Context, tx pgx.Tx, before, after domain.Screen) error {
	old, err := screenAuditFields(before)
	if err != nil {
		return err
	}

	current, err := screenAuditFields(after)
	if err != nil {
		return err
	}

	changes := map[string]domain.FieldChange{}

	for k := range current {
		if !reflect.DeepEqual(old[k], current[k]) {
			changes[k] = domain.FieldChange{Old: old[k], New: current[k]}
		}
	}

	if len(changes) == 0 {
		return nil
	}

	return insertAuditEntry(ctx, tx, domain.AuditEntry{
		EntityType: domain.EntityScreens, EntityID: after.ID, Action: domain.AuditUpdate, Changes: changes,
	})
}

// screenAuditFields are the fields of a link as the audit log shows them; all
// are nil without one. The name is among them, as a screen is deleted soon
// after its last link.
func screenAuditFields(s domain.Screen) (map[string]any, error) {
	out := map[string]any{
		"name": nil, "scope": nil, "uhs": nil, "expires_at": nil, "patients": nil, "messages": nil,
		"layout": nil, "selection": nil, "map": nil,
	}
	if s.Link == nil {
		return out, nil
	}

	l := s.Link
	out["name"], out["patients"], out["messages"] = s.Name, l.Patients, l.Messages
	out["scope"] = l.ScopeName
	out["expires_at"] = l.ExpiresAt.UTC().Format(time.RFC3339)

	if l.UHSID != "" {
		out["uhs"] = l.UHSID
	}

	state, err := json.Marshal(l.State)
	if err != nil {
		return nil, fmt.Errorf("encoding the state: %w", err)
	}

	// Decoded, so that the comparison ignores the order jsonb gives members.
	fields := map[string]any{}
	if err := json.Unmarshal(state, &fields); err != nil {
		return nil, fmt.Errorf("decoding the state: %w", err)
	}

	maps.Copy(out, fields)

	return out, nil
}

// Touch records that a screen was seen.
func (r *ScreenRepository) Touch(ctx context.Context, id string, now time.Time, every time.Duration) error {
	if _, err := r.pool.Exec(ctx, `UPDATE screens SET last_seen = $2 WHERE id = $1::uuid AND last_seen <= $3`,
		id, now, now.Add(-every)); err != nil {
		return fmt.Errorf("recording screen use: %w", err)
	}

	return nil
}

// Sweep clears expired links and deletes stale screens.
func (r *ScreenRepository) Sweep(ctx context.Context, now, staleBefore time.Time) error {
	err := pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		expired, err := tx.Exec(ctx, `UPDATE screens SET `+clearScreenLink+` WHERE expires_at <= $1`, now)
		if err != nil {
			return fmt.Errorf("clearing expired links: %w", err)
		}

		stale, err := tx.Exec(ctx, `DELETE FROM screens WHERE linked_at IS NULL AND last_seen < $1`, staleBefore)
		if err != nil {
			return fmt.Errorf("deleting stale screens: %w", err)
		}

		if expired.RowsAffected()+stale.RowsAffected() == 0 {
			return nil
		}

		return NotifyChanges(ctx, tx, []string{tableScreens})
	})
	if err != nil {
		return fmt.Errorf("sweeping screens: %w", err)
	}

	return nil
}
