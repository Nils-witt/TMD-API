package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"nilswitt.dev/tmd-kit/logout"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/slicesx"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// UserFunctionRepository implements usecase.UserFunctionRepository.
type UserFunctionRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.UserFunctionRepository = (*UserFunctionRepository)(nil)

// NewUserFunctionRepository creates a UserFunctionRepository.
func NewUserFunctionRepository(pool *pgxpool.Pool) *UserFunctionRepository {
	return &UserFunctionRepository{pool: pool}
}

// selectUserFunctions selects the active functions with their active
// permissions and groups, sorted.
const selectUserFunctions = `
SELECT f.id::text, f.name, f.description,
       ARRAY(SELECT p.permission FROM user_function_permissions p
             WHERE p.function = f.id AND p.deleted_at IS NULL ORDER BY p.permission),
       ARRAY(SELECT g.group_id::text FROM user_function_groups g JOIN groups gr ON gr.id = g.group_id
             WHERE g.function = f.id AND g.deleted_at IS NULL AND gr.deleted_at IS NULL ORDER BY g.group_id),
       f.views, f.responsive_pages,
       coalesce(f.uhs::text, ''), coalesce(u.name, ''), coalesce(u.scope::text, ''),
       f.can_receive_messages, f.always_cc,
       f.created_at, f.created_by, f.updated_at, f.updated_by
FROM user_functions f
LEFT JOIN uhs u ON u.id = f.uhs
WHERE f.deleted_at IS NULL`

func scanUserFunction(row pgx.Row) (domain.UserFunction, error) {
	var f domain.UserFunction
	if err := row.Scan(append([]any{
		&f.ID, &f.Name, &f.Description, &f.Permissions, &f.GroupIDs, &f.Views, &f.ResponsivePages,
		&f.UHSID, &f.UHSName, &f.UHSScopeID, &f.CanReceiveMessages, &f.AlwaysCC,
	},
		metaDest(&f.Meta)...)...); err != nil {
		return domain.UserFunction{}, fmt.Errorf("scanning user function: %w", err)
	}

	f.Permissions = slicesx.NonNil(f.Permissions)
	f.GroupIDs = slicesx.NonNil(f.GroupIDs)
	f.Views = slicesx.NonNil(f.Views)
	f.ResponsivePages = slicesx.NonNil(f.ResponsivePages)

	return f, nil
}

// List returns the active functions, ordered by name.
func (r *UserFunctionRepository) List(ctx context.Context) ([]domain.UserFunction, error) {
	rows, err := r.pool.Query(ctx, selectUserFunctions+` ORDER BY lower(f.name), f.id`)
	return collect(rows, err, scanUserFunction, "user functions")
}

// Get returns the active function with the UUID id.
func (r *UserFunctionRepository) Get(ctx context.Context, id string) (domain.UserFunction, error) {
	return getUserFunction(ctx, r.pool, id)
}

func getUserFunction(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, id string,
) (domain.UserFunction, error) {
	f, err := scanUserFunction(q.QueryRow(ctx, selectUserFunctions+` AND f.id = $1::uuid`, id))
	if notFound(err) {
		return domain.UserFunction{}, fmt.Errorf("%w: %q", domain.ErrUserFunctionNotFound, id)
	}

	return f, err
}

// Create stores the name, description and message flags of f.
func (r *UserFunctionRepository) Create(ctx context.Context, f domain.UserFunction) (domain.UserFunction, error) {
	var out domain.UserFunction

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		var id string
		if err := tx.QueryRow(ctx, `
INSERT INTO user_functions (name, description, can_receive_messages, always_cc) VALUES ($1, $2, $3, $4) RETURNING id::text`,
			f.Name, f.Description, f.CanReceiveMessages, f.AlwaysCC).Scan(&id); err != nil {
			return mapWriteErr(err)
		}

		var err error

		out, err = getUserFunction(ctx, tx, id)

		return err
	})

	return out, err
}

// Update changes the name, description and message flags of the function id
// through fn.
func (r *UserFunctionRepository) Update(ctx context.Context, id string, fn func(*domain.UserFunction) error) (domain.UserFunction, error) {
	var out domain.UserFunction

	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT 1 FROM user_functions WHERE id = $1::uuid FOR UPDATE`, id); err != nil && !notFound(err) {
			return fmt.Errorf("locking user function %q: %w", id, err)
		}

		f, err := getUserFunction(ctx, tx, id)
		if err != nil {
			return err
		}

		if err := fn(&f); err != nil {
			return err
		}

		if _, err := tx.Exec(ctx, `UPDATE user_functions SET name = $2, description = $3, can_receive_messages = $4, always_cc = $5
WHERE id = $1::uuid`, id, f.Name, f.Description, f.CanReceiveMessages, f.AlwaysCC); err != nil {
			return mapWriteErr(err)
		}

		out, err = getUserFunction(ctx, tx, id)

		return err
	})

	return out, err
}

// Delete soft-deletes the function id with its grants.
func (r *UserFunctionRepository) Delete(ctx context.Context, id string) error {
	return writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		if err := softDelete(ctx, tx, "user_functions", id); err != nil {
			if errors.Is(err, domain.ErrNotFound) {
				return fmt.Errorf("%w: %q", domain.ErrUserFunctionNotFound, id)
			}

			return err
		}

		for _, table := range []string{"user_function_permissions", "user_function_groups"} {
			if _, err := tx.Exec(ctx, `UPDATE `+table+` SET deleted_at = now()
WHERE function = $1::uuid AND deleted_at IS NULL`, id); err != nil {
				return fmt.Errorf("revoking %s of user function %q: %w", table, id, err)
			}
		}

		return nil
	})
}

// SetPermissions makes perms the permissions of the function id.
func (r *UserFunctionRepository) SetPermissions(ctx context.Context, id string, perms []string) error {
	return r.replace(ctx, id, "user_function_permissions", "permission", "text", perms)
}

// SetGroups makes groupIDs the groups that may choose the function id.
func (r *UserFunctionRepository) SetGroups(ctx context.Context, id string, groupIDs []string) error {
	return r.replace(ctx, id, "user_function_groups", "group_id", "uuid", groupIDs)
}

// SetViews makes views and pages the views and responsive pages of the
// function id.
func (r *UserFunctionRepository) SetViews(ctx context.Context, id string, views, pages []string) error {
	pages = slicesx.NonNil(pages)

	return writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE user_functions SET views = $2, responsive_pages = $3
WHERE id = $1::uuid AND deleted_at IS NULL`, id, views, pages)
		if err != nil {
			return fmt.Errorf("setting views of user function %q: %w", id, mapWriteErr(err))
		}

		if tag.RowsAffected() == 0 {
			return fmt.Errorf("%w: %q", domain.ErrUserFunctionNotFound, id)
		}

		return nil
	})
}

// replace revokes (soft-deletes) the rows of table for the function id whose
// column is not in values and inserts the missing ones, in one transaction.
// table, column and typ must be constants.
func (r *UserFunctionRepository) replace(ctx context.Context, id, table, column, typ string, values []string) error {
	values = slicesx.NonNil(values)

	return writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		// Serialises concurrent replacements of the same function.
		var one int

		err := tx.QueryRow(ctx, `SELECT 1 FROM user_functions WHERE id = $1::uuid AND deleted_at IS NULL FOR UPDATE`, id).Scan(&one)
		if notFound(err) {
			return fmt.Errorf("%w: %q", domain.ErrUserFunctionNotFound, id)
		}

		if err != nil {
			return fmt.Errorf("locking user function %q: %w", id, err)
		}

		if _, err := tx.Exec(ctx, `UPDATE `+table+` SET deleted_at = now()
WHERE function = $1::uuid AND deleted_at IS NULL AND NOT (`+column+`::text = ANY($2))`, id, values); err != nil {
			return fmt.Errorf("revoking %s of user function %q: %w", table, id, err)
		}

		if _, err := tx.Exec(ctx, `INSERT INTO `+table+` (function, `+column+`)
SELECT $1::uuid, v::`+typ+` FROM unnest($2::text[]) v
WHERE NOT EXISTS (SELECT 1 FROM `+table+` t
                  WHERE t.function = $1::uuid AND t.`+column+`::text = v AND t.deleted_at IS NULL)`, id, values); err != nil {
			return fmt.Errorf("granting %s of user function %q: %w", table, id, mapWriteErr(err))
		}

		return nil
	})
}

// ForGroupNames returns the active functions the active groups named names
// may choose, ordered by name. The functions of inactive UHS are left out.
func (r *UserFunctionRepository) ForGroupNames(ctx context.Context, names []string) ([]domain.UserFunction, error) {
	rows, err := r.pool.Query(ctx, selectUserFunctions+` AND EXISTS (
    SELECT 1 FROM user_function_groups fg JOIN groups g ON g.id = fg.group_id
    WHERE fg.function = f.id AND fg.deleted_at IS NULL AND g.deleted_at IS NULL AND g.name = ANY($1))
  AND (f.uhs IS NULL OR (u.active AND u.deleted_at IS NULL))
ORDER BY lower(f.name), f.id`, names)

	return collect(rows, err, scanUserFunction, "user functions of groups")
}

// UserPermissionRepository implements usecase.UserPermissionRepository.
type UserPermissionRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.UserPermissionRepository = (*UserPermissionRepository)(nil)

// NewUserPermissionRepository creates a UserPermissionRepository.
func NewUserPermissionRepository(pool *pgxpool.Pool) *UserPermissionRepository {
	return &UserPermissionRepository{pool: pool}
}

// ForUsername returns the permissions granted to the active user username.
func (r *UserPermissionRepository) ForUsername(ctx context.Context, username string) ([]string, error) {
	rows, err := r.pool.Query(ctx, `
SELECT p.permission FROM user_permissions p JOIN users u ON u.id = p.user_id
WHERE p.deleted_at IS NULL AND u.deleted_at IS NULL AND u.username = $1
ORDER BY p.permission`, username)

	return collectStrings(rows, err, "permissions of user")
}

// ForUser returns the permissions granted to the user with the UUID id.
func (r *UserPermissionRepository) ForUser(ctx context.Context, userID string) ([]string, error) {
	rows, err := r.pool.Query(ctx, `
SELECT permission FROM user_permissions WHERE user_id = $1::uuid AND deleted_at IS NULL ORDER BY permission`, userID)

	return collectStrings(rows, err, "permissions of user")
}

// ReplaceForUser revokes the grants of the user not in perms and grants the
// missing ones, in one transaction.
func (r *UserPermissionRepository) ReplaceForUser(ctx context.Context, userID string, perms []string) error {
	perms = slicesx.NonNil(perms)

	return writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id = $1::uuid FOR UPDATE`, userID); err != nil {
			return fmt.Errorf("locking user %q: %w", userID, err)
		}

		if _, err := tx.Exec(ctx, `
UPDATE user_permissions SET deleted_at = now()
WHERE user_id = $1::uuid AND deleted_at IS NULL AND NOT (permission = ANY($2))`, userID, perms); err != nil {
			return fmt.Errorf("revoking permissions of user %q: %w", userID, err)
		}

		if _, err := tx.Exec(ctx, `
INSERT INTO user_permissions (user_id, permission)
SELECT $1::uuid, p FROM unnest($2::text[]) p
WHERE NOT EXISTS (SELECT 1 FROM user_permissions up
                  WHERE up.user_id = $1::uuid AND up.permission = p AND up.deleted_at IS NULL)`, userID, perms); err != nil {
			return fmt.Errorf("granting permissions of user %q: %w", userID, mapWriteErr(err))
		}

		return nil
	})
}

// SessionRepository implements usecase.SessionRepository. Sessions are not
// audited: their writes need no actor.
type SessionRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.SessionRepository = (*SessionRepository)(nil)

// NewSessionRepository creates a SessionRepository.
func NewSessionRepository(pool *pgxpool.Pool) *SessionRepository {
	return &SessionRepository{pool: pool}
}

const selectSessions = `
SELECT id::text, (SELECT u.username FROM users u WHERE u.id = sessions.user_id), coalesce(function::text, '` + domain.AllPermissionsFunctionID + `'), function_name,
       coalesce(scope::text, ''), scope_name, user_agent, created_at, last_seen, ended_at, coalesce(end_reason, ''),
       coalesce(uhs::text, ''), subject, oidc_sid
FROM sessions`

func scanSession(row pgx.Row) (domain.Session, error) {
	var (
		s      domain.Session
		reason string
	)
	if err := row.Scan(&s.ID, &s.Username, &s.FunctionID, &s.FunctionName, &s.ScopeID, &s.ScopeName,
		&s.UserAgent, &s.CreatedAt, &s.LastSeen, &s.EndedAt, &reason, &s.UHSID, &s.Subject, &s.ProviderSID); err != nil {
		return domain.Session{}, fmt.Errorf("scanning session: %w", err)
	}

	s.EndReason = domain.SessionEndReason(reason)

	return s, nil
}

// Create stores s.
func (r *SessionRepository) Create(ctx context.Context, s domain.Session) (domain.Session, error) {
	var function *string
	if s.FunctionID != domain.AllPermissionsFunctionID {
		function = &s.FunctionID
	}

	var id string

	err := r.pool.QueryRow(ctx, `
INSERT INTO sessions (user_id, function, function_name, scope, scope_name, user_agent, uhs, subject, oidc_sid)
SELECT u.id, $2::uuid, $3, $4::uuid, $5, $6, $7::uuid, $8, $9 FROM users u WHERE u.username = lower($1)
RETURNING id::text`,
		s.Username, function, s.FunctionName, nullIfEmpty(s.ScopeID), s.ScopeName, s.UserAgent, nullIfEmpty(s.UHSID),
		s.Subject, s.ProviderSID).Scan(&id)
	if notFound(err) {
		return domain.Session{}, fmt.Errorf("creating session: %w: user %q does not exist", domain.ErrInvalidReference, s.Username)
	}

	if err != nil {
		return domain.Session{}, fmt.Errorf("creating session: %w", mapWriteErr(err))
	}

	return r.Get(ctx, id)
}

// Get returns the session with the UUID id, ended or not.
func (r *SessionRepository) Get(ctx context.Context, id string) (domain.Session, error) {
	return scanOne(r.pool.QueryRow(ctx, selectSessions+` WHERE id = $1::uuid`, id), scanSession, "session", id)
}

// Touch sets the active session's last use to now unless it was set less
// than every ago.
func (r *SessionRepository) Touch(ctx context.Context, id string, now time.Time, every time.Duration) error {
	if _, err := r.pool.Exec(ctx, `UPDATE sessions SET last_seen = $2
WHERE id = $1::uuid AND ended_at IS NULL AND last_seen <= $3`, id, now, now.Add(-every)); err != nil {
		return fmt.Errorf("recording session use: %w", err)
	}

	return nil
}

// End ends the active session id.
func (r *SessionRepository) End(ctx context.Context, id string, reason domain.SessionEndReason, now time.Time) error {
	if _, err := r.pool.Exec(ctx, `UPDATE sessions SET ended_at = $2, end_reason = $3
WHERE id = $1::uuid AND ended_at IS NULL`, id, now, string(reason)); err != nil {
		return fmt.Errorf("ending session: %w", err)
	}

	return nil
}

// EndForFunction ends the active sessions of the function functionID.
func (r *SessionRepository) EndForFunction(ctx context.Context, functionID string, reason domain.SessionEndReason, now time.Time) error {
	if _, err := r.pool.Exec(ctx, `UPDATE sessions SET ended_at = $2, end_reason = $3
WHERE function = $1::uuid AND ended_at IS NULL`, functionID, now, string(reason)); err != nil {
		return fmt.Errorf("ending sessions of user function: %w", err)
	}

	return nil
}

// EndForLogout ends the active sessions l revokes, with the reason
// domain.SessionLogout, and returns how many. The condition mirrors
// logout.Logout.RevokesSession.
func (r *SessionRepository) EndForLogout(ctx context.Context, l logout.Logout, now time.Time) (int, error) {
	tag, err := r.pool.Exec(ctx, `UPDATE sessions SET ended_at = $1, end_reason = $2
WHERE ended_at IS NULL AND created_at <= $3 AND CASE
    WHEN $5 <> '' AND oidc_sid <> '' THEN oidc_sid = $5 AND ($4 = '' OR subject = $4)
    ELSE $4 <> '' AND subject = $4
END`, now, string(domain.SessionLogout), l.RevokesSessionsBefore(now), l.Subject, l.SID)
	if err != nil {
		return 0, fmt.Errorf("ending sessions of logout: %w", err)
	}

	return int(tag.RowsAffected()), nil
}

// ListActive returns the active sessions of username ("" for every user),
// newest first.
func (r *SessionRepository) ListActive(ctx context.Context, username string) ([]domain.Session, error) {
	rows, err := r.pool.Query(ctx, selectSessions+` WHERE ended_at IS NULL AND ($1::text = '' OR user_id = `+userIDOf("$1")+`)
ORDER BY id DESC`, username)

	return collect(rows, err, scanSession, "sessions")
}
