package usecase

import (
	"context"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// ImapAccountRepository persists the IMAP accounts with their encrypted
// passwords and fetch state. List and Get return the active accounts with
// PasswordSet and State.
type ImapAccountRepository interface {
	// List returns the active accounts by name.
	List(ctx context.Context) ([]domain.ImapAccount, error)
	Get(ctx context.Context, id string) (domain.ImapAccount, error)
	// Create stores a with a fresh state (baseline now). An inactive scope is
	// domain.ErrInvalidReference, a taken name domain.ErrDuplicate.
	Create(ctx context.Context, a domain.ImapAccount) (domain.ImapAccount, error)
	// Update changes the account as fn decides and starts its import over
	// (baseline now) when domain.NeedsBaseline says so.
	Update(ctx context.Context, id string, fn func(*domain.ImapAccount) error) (domain.ImapAccount, error)
	// Delete soft-deletes the account and drops its password.
	Delete(ctx context.Context, id string) error
	// SetPassword stores the sealed password of the active account id.
	SetPassword(ctx context.Context, id string, s domain.SealedSecret) (domain.ImapAccount, error)
	// Password returns the sealed password of the account id; ok is false
	// without one.
	Password(ctx context.Context, id string) (s domain.SealedSecret, ok bool, err error)
	// PasswordKeyIDs returns the distinct key IDs the stored passwords are
	// sealed with.
	PasswordKeyIDs(ctx context.Context) ([]string, error)
	// SaveProgress stores how far the import of the account id got: its
	// folder, baseline, UIDVALIDITY, last UID and fetch time.
	SaveProgress(ctx context.Context, id string, st domain.ImapAccountState) error
	// SetConnection records the account's connection state and last error,
	// announcing imap_accounts when they changed.
	SetConnection(ctx context.Context, id string, connected bool, lastError string) error
}

// FunctionEmailAddressRepository persists the email addresses of user
// functions.
type FunctionEmailAddressRepository interface {
	// List returns the active addresses of active functions by address.
	List(ctx context.Context) ([]domain.FunctionEmailAddress, error)
	Get(ctx context.Context, id string) (domain.FunctionEmailAddress, error)
	// Create stores a; an inactive function is domain.ErrInvalidReference, a
	// taken address domain.ErrDuplicate.
	Create(ctx context.Context, a domain.FunctionEmailAddress) (domain.FunctionEmailAddress, error)
	Update(ctx context.Context, id string, fn func(*domain.FunctionEmailAddress) error) (domain.FunctionEmailAddress, error)
	Delete(ctx context.Context, id string) error
}

// InboundEmailRepository persists the log of fetched mail.
type InboundEmailRepository interface {
	// List returns a page of the account's mails, newest first.
	List(ctx context.Context, f domain.InboundEmailFilter) ([]domain.InboundEmail, error)
	Get(ctx context.Context, id string) (domain.InboundEmail, error)
	// FindByUID returns the mail logged for the account's folder generation
	// and UID; ok is false if there is none.
	FindByUID(ctx context.Context, accountID string, uidValidity, uid uint32) (e domain.InboundEmail, ok bool, err error)
	// ByMessage returns the mail the message id was imported from.
	ByMessage(ctx context.Context, messageID string) (domain.InboundEmail, error)
	Create(ctx context.Context, e domain.InboundEmail) (domain.InboundEmail, error)
	// Update changes the outcome of the mail id (status, reason, message)
	// as fn decides.
	Update(ctx context.Context, id string, fn func(*domain.InboundEmail) error) (domain.InboundEmail, error)
}

// SecretBox seals and opens secrets kept in the database.
type SecretBox interface {
	KeyID() string
	// Seal encrypts plaintext bound to aad (the owning entity's ID).
	Seal(plaintext []byte, aad string) (domain.SealedSecret, error)
	Open(s domain.SealedSecret, aad string) ([]byte, error)
}

// EmailParser reads a raw mail (RFC 5322).
type EmailParser interface {
	Parse(raw []byte) (domain.ParsedEmail, error)
}

// ImapConfig is how to reach and log in to an IMAP account.
type ImapConfig struct {
	Host       string
	Port       int
	TLSMode    domain.ImapTLSMode
	SkipVerify bool
	Username   string
	Password   string
}

// ImapMailbox describes a selected folder.
type ImapMailbox struct {
	UIDValidity uint32
	UIDNext     uint32
	Messages    uint32
}

// ImapDialer connects and logs in to IMAP servers.
type ImapDialer interface {
	Dial(ctx context.Context, cfg ImapConfig) (ImapConn, error)
}

// ImapConn is a logged-in IMAP connection. It is used by one goroutine at
// a time.
type ImapConn interface {
	// Select opens the folder read-write.
	Select(ctx context.Context, folder string) (ImapMailbox, error)
	// FirstUIDSince returns the lowest UID of the selected folder whose
	// arrival (INTERNALDATE) is at or after since; ok is false if none is.
	FirstUIDSince(ctx context.Context, since time.Time) (uid uint32, ok bool, err error)
	// UIDsAfter returns the UIDs greater than uid, ascending.
	UIDsAfter(ctx context.Context, uid uint32) ([]uint32, error)
	// Size returns the size of the mail uid in bytes.
	Size(ctx context.Context, uid uint32) (int64, error)
	// Fetch returns the raw mail uid without marking it seen.
	Fetch(ctx context.Context, uid uint32) ([]byte, error)
	// MarkSeen adds \Seen to the mail uid.
	MarkSeen(ctx context.Context, uid uint32) error
	// CanIdle reports whether the server supports IDLE.
	CanIdle() bool
	// Wait blocks until the selected folder may have new mail: with IDLE
	// until the server announces some or maxWait passes, else for maxWait.
	Wait(ctx context.Context, maxWait time.Duration) error
	Close() error
}
