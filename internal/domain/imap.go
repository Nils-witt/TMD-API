package domain

import (
	"errors"
	"time"
)

// ErrSecretsUnavailable means no SECRET_ENCRYPTION_KEY is configured, so a
// secret such as an IMAP password can be neither stored nor read.
var ErrSecretsUnavailable = errors.New("SECRET_ENCRYPTION_KEY is not configured")

// ImapTLSMode is how an IMAP account's connection is secured.
type ImapTLSMode string

// The TLS modes.
const (
	// ImapTLS is implicit TLS (usually port 993).
	ImapTLS ImapTLSMode = "tls"
	// ImapStartTLS upgrades a plain connection (usually port 143).
	ImapStartTLS ImapTLSMode = "starttls"
	// ImapNoTLS sends everything, the password included, in the clear.
	ImapNoTLS ImapTLSMode = "none"
)

// Limits and defaults of IMAP accounts.
const (
	MaxImapAccountNameLength = 100
	MaxImapHostLength        = 255
	MaxImapUsernameLength    = 255
	MaxImapFolderLength      = 255
	MaxImapPasswordLength    = 1024
	DefaultImapFolder        = "INBOX"
	DefaultImapPollInterval  = time.Minute
	MinImapPollInterval      = 10 * time.Second
	MaxImapPollInterval      = 24 * time.Hour
	MaxEmailAddressLength    = 254
)

// ImapAccount is a mailbox the API fetches mail from and turns into
// messages to the user functions the mail is addressed to. The password is
// write-only: PasswordSet tells whether one is stored.
type ImapAccount struct {
	ID         string
	Name       string
	Enabled    bool
	Host       string
	Port       int
	TLSMode    ImapTLSMode
	SkipVerify bool
	Username   string
	// Folder is the mailbox fetched from, INBOX by default.
	Folder string
	// PollInterval is how often the folder is checked when the server lacks
	// IDLE.
	PollInterval time.Duration
	// ScopeID is the scope the messages are written in, empty for Global.
	ScopeID     string
	PasswordSet bool
	// PasswordUpdatedAt is when the password was last set (zero without
	// one), so a running fetcher notices a new password.
	PasswordUpdatedAt time.Time
	State             ImapAccountState
	Meta
}

// ImapAccountState is how far the API got in an account's folder and how
// the fetching instance reaches the server.
type ImapAccountState struct {
	// Folder is the folder the progress refers to.
	Folder string
	// BaselineAt is when the account was created, re-enabled or its folder
	// changed: only mail that arrived since is imported.
	BaselineAt time.Time
	// UIDValidity and LastUID are the folder's UIDVALIDITY and the last UID
	// processed; LastUID is nil until the first UID after BaselineAt is
	// known.
	UIDValidity *uint32
	LastUID     *uint32
	LastFetchAt *time.Time
	// Connected and ConnectedSince are the connection as the fetching
	// instance sees it; LastError is the last failure, empty after a
	// successful fetch.
	Connected      bool
	ConnectedSince *time.Time
	LastError      string
}

// NeedsBaseline reports whether changing an account from old to updated
// starts its import over at the time of the change: when it is enabled again
// or fetches from another folder.
func NeedsBaseline(old, updated ImapAccount) bool {
	return (!old.Enabled && updated.Enabled) || old.Folder != updated.Folder
}

// SealedSecret is a secret encrypted with the key KeyID.
type SealedSecret struct {
	KeyID      string
	Nonce      []byte
	Ciphertext []byte
}

// FunctionEmailAddress is an email address of a user function: mail sent to
// it becomes a message to the function. Addresses are unique, compared
// case-insensitively, and stored in lower case.
type FunctionEmailAddress struct {
	ID           string
	FunctionID   string
	FunctionName string
	Address      string
	Meta
}

// InboundEmailStatus is the outcome of importing a mail.
type InboundEmailStatus string

// The outcomes.
const (
	// EmailImported became a message to every function it matched.
	EmailImported InboundEmailStatus = "imported"
	// EmailPartial became a message, but some matched functions were left
	// out (InboundEmail.Reason names them).
	EmailPartial InboundEmailStatus = "partial"
	// EmailUnmatched matched no function's address; it stays unread in the
	// mailbox.
	EmailUnmatched InboundEmailStatus = "unmatched"
	// EmailFailed could not be imported (InboundEmail.Reason tells why).
	EmailFailed InboundEmailStatus = "failed"
	// EmailTooLarge was larger than MAX_UPLOAD_BYTES and not fetched.
	EmailTooLarge InboundEmailStatus = "too_large"
)

// Retryable reports whether a mail with status s can be imported again from
// its stored .eml.
func (s InboundEmailStatus) Retryable() bool {
	return s == EmailFailed || s == EmailUnmatched
}

// Imported reports whether a mail with status s became a message.
func (s InboundEmailStatus) Imported() bool {
	return s == EmailImported || s == EmailPartial
}

// InboundEmail is a mail fetched from an IMAP account, logged with its raw
// .eml (RawDigest, empty for a mail too large to fetch) and the message it
// became.
type InboundEmail struct {
	ID              string
	AccountID       string
	MessageIDHeader string
	FromAddress     string
	FromName        string
	To              []string
	Cc              []string
	Subject         string
	SentAt          *time.Time
	RawDigest       string
	Size            int64
	Status          InboundEmailStatus
	Reason          string
	UID             uint32
	UIDValidity     uint32
	// MessageID is the message the mail became, empty unless imported.
	MessageID string
	Meta
}

// InboundEmailFilter selects the mails of an account.
type InboundEmailFilter struct {
	AccountID string
	// Status, if set, keeps the mails with that status.
	Status InboundEmailStatus
	Page
}

// ParsedEmail is the content of a mail as the import needs it. Addresses
// are bare and in lower case.
type ParsedEmail struct {
	MessageID   string
	FromAddress string
	FromName    string
	To          []string
	Cc          []string
	Subject     string
	SentAt      *time.Time
	// Text is the text/plain part, or the HTML part converted to text.
	Text        string
	Attachments []EmailAttachment
}

// EmailAttachment is a file attached to a mail.
type EmailAttachment struct {
	Filename    string
	ContentType string
	Content     []byte
}
