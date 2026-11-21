package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// ImapAccountRepository implements usecase.ImapAccountRepository.
type ImapAccountRepository struct {
	pool *pgxpool.Pool
}

var _ usecase.ImapAccountRepository = (*ImapAccountRepository)(nil)

// NewImapAccountRepository creates an ImapAccountRepository.
func NewImapAccountRepository(pool *pgxpool.Pool) *ImapAccountRepository {
	return &ImapAccountRepository{pool: pool}
}

var selectImapAccounts = `SELECT a.id::text, a.name, a.enabled, a.host, a.port, a.tls_mode, a.skip_verify, a.username,
       a.folder, a.poll_interval, coalesce(a.scope::text, ''),
       s.updated_at,
       coalesce(st.folder, ''), coalesce(st.baseline_at, a.created_at), st.uidvalidity, st.last_uid, st.last_fetch_at,
       coalesce(st.connected, false), st.connected_since, coalesce(st.last_error, ''), ` + metaColumns("a") + `
FROM imap_accounts a
LEFT JOIN imap_account_secrets s ON s.account = a.id
LEFT JOIN imap_account_state st ON st.account = a.id
WHERE a.deleted_at IS NULL`

func scanImapAccount(row pgx.Row) (domain.ImapAccount, error) {
	var a domain.ImapAccount
	var tlsMode string
	var poll int
	var pwAt *time.Time
	var validity, lastUID *int64
	if err := row.Scan(append([]any{
		&a.ID, &a.Name, &a.Enabled, &a.Host, &a.Port, &tlsMode, &a.SkipVerify, &a.Username,
		&a.Folder, &poll, &a.ScopeID, &pwAt,
		&a.State.Folder, &a.State.BaselineAt, &validity, &lastUID, &a.State.LastFetchAt,
		&a.State.Connected, &a.State.ConnectedSince, &a.State.LastError,
	}, metaDest(&a.Meta)...)...); err != nil {
		return domain.ImapAccount{}, fmt.Errorf("scanning IMAP account: %w", err)
	}
	a.TLSMode = domain.ImapTLSMode(tlsMode)
	a.PollInterval = time.Duration(poll) * time.Second
	if pwAt != nil {
		a.PasswordSet, a.PasswordUpdatedAt = true, *pwAt
	}
	a.State.UIDValidity = uint32Ptr(validity)
	a.State.LastUID = uint32Ptr(lastUID)
	return a, nil
}

func uint32Ptr(v *int64) *uint32 {
	if v == nil {
		return nil
	}
	u := uint32(*v) //nolint:gosec // stored from uint32 values
	return &u
}

func int64Ptr(v *uint32) *int64 {
	if v == nil {
		return nil
	}
	i := int64(*v)
	return &i
}

// List returns the active accounts by name.
func (r *ImapAccountRepository) List(ctx context.Context) ([]domain.ImapAccount, error) {
	rows, err := r.pool.Query(ctx, selectImapAccounts+` ORDER BY lower(a.name), a.id`)
	return collect(rows, err, scanImapAccount, "IMAP accounts")
}

// Get returns the active account with the UUID id.
func (r *ImapAccountRepository) Get(ctx context.Context, id string) (domain.ImapAccount, error) {
	return scanOne(r.pool.QueryRow(ctx, selectImapAccounts+` AND a.id = $1::uuid`, id), scanImapAccount, "IMAP account", id)
}

func getImapAccount(ctx context.Context, tx pgx.Tx, id, suffix string) (domain.ImapAccount, error) {
	return scanOne(tx.QueryRow(ctx, selectImapAccounts+` AND a.id = $1::uuid`+suffix, id), scanImapAccount, "IMAP account", id)
}

func mapImapWriteErr(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return fmt.Errorf("%w: an IMAP account of that name exists", domain.ErrDuplicate)
	}
	return mapWriteErr(err)
}

// Create inserts a with a fresh state.
func (r *ImapAccountRepository) Create(ctx context.Context, a domain.ImapAccount) (domain.ImapAccount, error) {
	var out domain.ImapAccount
	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		if a.ScopeID != "" {
			if err := requireActive(ctx, tx, "scopes", "scope", a.ScopeID); err != nil {
				return err
			}
		}
		var id string
		if err := tx.QueryRow(ctx, `
INSERT INTO imap_accounts (name, enabled, host, port, tls_mode, skip_verify, username, folder, poll_interval, scope)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10::uuid) RETURNING id::text`,
			a.Name, a.Enabled, a.Host, a.Port, string(a.TLSMode), a.SkipVerify, a.Username, a.Folder,
			int(a.PollInterval/time.Second), nullIfEmpty(a.ScopeID)).Scan(&id); err != nil {
			return mapImapWriteErr(err)
		}
		if err := resetImapState(ctx, tx, id, a.Folder); err != nil {
			return err
		}
		var err error
		out, err = getImapAccount(ctx, tx, id, "")
		return err
	})
	return out, err
}

// resetImapState starts the import of account id in folder over: only mail
// arriving from now on is imported.
func resetImapState(ctx context.Context, tx pgx.Tx, id, folder string) error {
	if _, err := tx.Exec(ctx, `
INSERT INTO imap_account_state (account, folder, baseline_at) VALUES ($1::uuid, $2, now())
ON CONFLICT (account) DO UPDATE SET folder = EXCLUDED.folder, baseline_at = now(),
    uidvalidity = NULL, last_uid = NULL, last_error = ''`, id, folder); err != nil {
		return fmt.Errorf("resetting the IMAP state: %w", err)
	}
	return nil
}

// Update changes the active account id as fn decides.
func (r *ImapAccountRepository) Update(ctx context.Context, id string, fn func(*domain.ImapAccount) error) (domain.ImapAccount, error) {
	var out domain.ImapAccount
	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		old, err := getImapAccount(ctx, tx, id, " FOR UPDATE OF a")
		if err != nil {
			return err
		}
		a := old
		if err := fn(&a); err != nil {
			return err
		}
		if a.ScopeID != "" && a.ScopeID != old.ScopeID {
			if err := requireActive(ctx, tx, "scopes", "scope", a.ScopeID); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `
UPDATE imap_accounts SET name = $2, enabled = $3, host = $4, port = $5, tls_mode = $6, skip_verify = $7,
    username = $8, folder = $9, poll_interval = $10, scope = $11::uuid
WHERE id = $1::uuid`,
			id, a.Name, a.Enabled, a.Host, a.Port, string(a.TLSMode), a.SkipVerify, a.Username, a.Folder,
			int(a.PollInterval/time.Second), nullIfEmpty(a.ScopeID)); err != nil {
			return mapImapWriteErr(err)
		}
		if domain.NeedsBaseline(old, a) {
			if err := resetImapState(ctx, tx, id, a.Folder); err != nil {
				return err
			}
		}
		out, err = getImapAccount(ctx, tx, id, "")
		return err
	})
	return out, err
}

// Delete soft-deletes the active account id and drops its password.
func (r *ImapAccountRepository) Delete(ctx context.Context, id string) error {
	return writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		if err := softDelete(ctx, tx, "imap_accounts", id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM imap_account_secrets WHERE account = $1::uuid`, id); err != nil {
			return fmt.Errorf("deleting the IMAP password: %w", err)
		}
		return nil
	})
}

// notifyImapAccounts announces a change of the accounts that the audit log
// does not record (passwords, state).
func notifyImapAccounts(ctx context.Context, q interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
},
) error {
	if _, err := q.Exec(ctx, `SELECT pg_notify('`+changesChannel+`', '`+usecase.ImapAccountsChangeType+`')`); err != nil {
		return fmt.Errorf("announcing the change: %w", err)
	}
	return nil
}

// SetPassword stores the sealed password of the active account id.
func (r *ImapAccountRepository) SetPassword(ctx context.Context, id string, s domain.SealedSecret) (domain.ImapAccount, error) {
	var out domain.ImapAccount
	err := writeTx(ctx, r.pool, func(tx pgx.Tx) error {
		if _, err := getImapAccount(ctx, tx, id, " FOR UPDATE OF a"); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `
INSERT INTO imap_account_secrets (account, key_id, nonce, ciphertext) VALUES ($1::uuid, $2, $3, $4)
ON CONFLICT (account) DO UPDATE SET key_id = EXCLUDED.key_id, nonce = EXCLUDED.nonce,
    ciphertext = EXCLUDED.ciphertext, updated_at = now()`, id, s.KeyID, s.Nonce, s.Ciphertext); err != nil {
			return fmt.Errorf("storing the IMAP password: %w", mapWriteErr(err))
		}
		if err := notifyImapAccounts(ctx, tx); err != nil {
			return err
		}
		var err error
		out, err = getImapAccount(ctx, tx, id, "")
		return err
	})
	return out, err
}

// Password returns the sealed password of the active account id.
func (r *ImapAccountRepository) Password(ctx context.Context, id string) (domain.SealedSecret, bool, error) {
	var s domain.SealedSecret
	err := r.pool.QueryRow(ctx, `SELECT s.key_id, s.nonce, s.ciphertext FROM imap_account_secrets s
JOIN imap_accounts a ON a.id = s.account WHERE s.account = $1::uuid AND a.deleted_at IS NULL`, id).
		Scan(&s.KeyID, &s.Nonce, &s.Ciphertext)
	if notFound(err) {
		return domain.SealedSecret{}, false, nil
	}
	if err != nil {
		return domain.SealedSecret{}, false, fmt.Errorf("loading the IMAP password: %w", err)
	}
	return s, true, nil
}

// PasswordKeyIDs returns the distinct key IDs of the stored passwords.
func (r *ImapAccountRepository) PasswordKeyIDs(ctx context.Context) ([]string, error) {
	rows, err := r.pool.Query(ctx, `SELECT DISTINCT key_id FROM imap_account_secrets ORDER BY key_id`)
	return collectStrings(rows, err, "secret key ids")
}

// SaveProgress stores the import state of the account id.
func (r *ImapAccountRepository) SaveProgress(ctx context.Context, id string, st domain.ImapAccountState) error {
	if _, err := r.pool.Exec(ctx, `
INSERT INTO imap_account_state (account, folder, baseline_at, uidvalidity, last_uid, last_fetch_at)
VALUES ($1::uuid, $2, $3, $4, $5, $6)
ON CONFLICT (account) DO UPDATE SET folder = EXCLUDED.folder, baseline_at = EXCLUDED.baseline_at,
    uidvalidity = EXCLUDED.uidvalidity, last_uid = EXCLUDED.last_uid, last_fetch_at = EXCLUDED.last_fetch_at`,
		id, st.Folder, st.BaselineAt, int64Ptr(st.UIDValidity), int64Ptr(st.LastUID), st.LastFetchAt); err != nil {
		return fmt.Errorf("saving the IMAP state: %w", err)
	}
	return nil
}

// SetConnection records the connection of the account id, announcing a
// change.
func (r *ImapAccountRepository) SetConnection(ctx context.Context, id string, connected bool, lastError string) error {
	tag, err := r.pool.Exec(ctx, `
UPDATE imap_account_state SET connected = $2, last_error = $3,
    connected_since = CASE WHEN $2 AND NOT connected THEN now() WHEN $2 THEN connected_since END
WHERE account = $1::uuid AND (connected IS DISTINCT FROM $2 OR last_error IS DISTINCT FROM $3)`,
		id, connected, lastError)
	if err != nil {
		return fmt.Errorf("recording the IMAP connection: %w", err)
	}
	if tag.RowsAffected() > 0 {
		return notifyImapAccounts(ctx, r.pool)
	}
	return nil
}
