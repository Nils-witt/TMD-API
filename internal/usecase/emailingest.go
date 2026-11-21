package usecase

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// emailTransmissionWay is the name of the transmission way messages from
// mail get, when an active way of that name exists.
const emailTransmissionWay = "Email"

// EmailIngest turns fetched mail into messages: it stores the .eml, parses
// it, matches its To and Cc addresses to the user functions' addresses,
// writes the message with the attachments and logs the outcome. It does not
// know IMAP.
type EmailIngest struct {
	blobs     BlobStore
	parser    EmailParser
	addresses FunctionEmailAddressRepository
	emails    InboundEmailRepository
	messages  *MessageService
	catalogs  CatalogRepository
	maxBytes  int64
	log       *slog.Logger
}

// EmailIngestDeps are the dependencies of an EmailIngest.
type EmailIngestDeps struct {
	Blobs     BlobStore
	Parser    EmailParser
	Addresses FunctionEmailAddressRepository
	Emails    InboundEmailRepository
	Messages  *MessageService
	// Catalogs finds the transmission way "Email".
	Catalogs CatalogRepository
	// MaxBytes is the largest mail imported (MAX_UPLOAD_BYTES).
	MaxBytes int64
	Log      *slog.Logger
}

// NewEmailIngest creates an EmailIngest.
func NewEmailIngest(d EmailIngestDeps) *EmailIngest {
	return &EmailIngest{
		blobs: d.Blobs, parser: d.Parser, addresses: d.Addresses, emails: d.Emails, messages: d.Messages,
		catalogs: d.Catalogs, maxBytes: d.MaxBytes, log: d.Log,
	}
}

// MaxBytes is the largest mail imported; larger ones are logged as
// domain.EmailTooLarge without being fetched.
func (i *EmailIngest) MaxBytes() int64 { return i.maxBytes }

// Ingest imports the raw mail uid of the account's folder generation
// uidValidity and logs it. A mail logged already is returned as it is, so a
// mail fetched again after a crash is not imported twice. An error means the
// mail could not be logged (storage or database down) and should be fetched
// again later; problems of the mail itself are logged as domain.EmailFailed.
func (i *EmailIngest) Ingest(ctx context.Context, a domain.ImapAccount, uidValidity, uid uint32, raw []byte) (domain.InboundEmail, error) {
	if e, ok, err := i.emails.FindByUID(ctx, a.ID, uidValidity, uid); err != nil || ok {
		return e, err
	}
	if int64(len(raw)) > i.maxBytes {
		return i.RecordTooLarge(ctx, a, uidValidity, uid, int64(len(raw)))
	}
	digest, size, err := i.blobs.Put(ctx, bytes.NewReader(raw))
	if err != nil {
		return domain.InboundEmail{}, fmt.Errorf("storing the .eml: %w", err)
	}
	e := domain.InboundEmail{AccountID: a.ID, RawDigest: digest, Size: size, UID: uid, UIDValidity: uidValidity}
	if err := i.process(ctx, a, raw, &e); err != nil {
		return domain.InboundEmail{}, err
	}
	out, err := i.emails.Create(ctx, e)
	if err != nil {
		return domain.InboundEmail{}, fmt.Errorf("logging inbound email: %w", err)
	}
	i.logOutcome(a, out)
	return out, nil
}

// RecordTooLarge logs the mail uid of size bytes as domain.EmailTooLarge.
func (i *EmailIngest) RecordTooLarge(ctx context.Context, a domain.ImapAccount, uidValidity, uid uint32, size int64) (domain.InboundEmail, error) {
	if e, ok, err := i.emails.FindByUID(ctx, a.ID, uidValidity, uid); err != nil || ok {
		return e, err
	}
	out, err := i.emails.Create(ctx, domain.InboundEmail{
		AccountID: a.ID, Size: size, UID: uid, UIDValidity: uidValidity, Status: domain.EmailTooLarge,
		Reason: fmt.Sprintf("the mail has %d bytes, more than the limit of %d", size, i.maxBytes),
	})
	if err != nil {
		return domain.InboundEmail{}, fmt.Errorf("logging inbound email: %w", err)
	}
	i.logOutcome(a, out)
	return out, nil
}

// Retry imports the logged mail e of account a again from its stored .eml.
func (i *EmailIngest) Retry(ctx context.Context, a domain.ImapAccount, e domain.InboundEmail) (domain.InboundEmail, error) {
	raw, err := i.readBlob(ctx, e.RawDigest)
	if err != nil {
		return domain.InboundEmail{}, err
	}
	out, err := i.emails.Update(ctx, e.ID, func(cur *domain.InboundEmail) error {
		if !cur.Status.Retryable() {
			return fmt.Errorf("%w: only a failed or unmatched mail can be retried", domain.ErrConflict)
		}
		return i.process(ctx, a, raw, cur)
	})
	if err != nil {
		return domain.InboundEmail{}, fmt.Errorf("retrying inbound email %q: %w", e.ID, err)
	}
	i.logOutcome(a, out)
	return out, nil
}

func (i *EmailIngest) readBlob(ctx context.Context, digest string) ([]byte, error) {
	r, err := i.blobs.Open(ctx, digest)
	if err != nil {
		return nil, fmt.Errorf("opening the .eml: %w", err)
	}
	defer func() { _ = r.Close() }()
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(r); err != nil {
		return nil, fmt.Errorf("reading the .eml: %w", err)
	}
	return buf.Bytes(), nil
}

// process parses raw, matches it and writes its message, setting the
// parsed fields and the outcome of e. It returns an error only for
// failures that are not the mail's.
func (i *EmailIngest) process(ctx context.Context, a domain.ImapAccount, raw []byte, e *domain.InboundEmail) error {
	e.MessageID, e.Reason = "", ""
	p, err := i.parser.Parse(raw)
	if err != nil {
		e.Status, e.Reason = domain.EmailFailed, "the mail cannot be read: "+err.Error()
		return nil //nolint:nilerr // a mail that cannot be read is logged as failed, not retried
	}
	e.MessageIDHeader, e.FromAddress, e.FromName = p.MessageID, p.FromAddress, p.FromName
	e.To, e.Cc, e.Subject, e.SentAt = nonNil(p.To), nonNil(p.Cc), p.Subject, p.SentAt

	addrs, err := i.addresses.List(ctx)
	if err != nil {
		return fmt.Errorf("loading function email addresses: %w", err)
	}
	byAddress := make(map[string]string, len(addrs))
	for _, ad := range addrs {
		byAddress[ad.Address] = ad.FunctionID
	}
	match := func(list []string) []string {
		var ids []string
		for _, addr := range list {
			if id, ok := byAddress[addr]; ok {
				ids = append(ids, id)
			}
		}
		return ids
	}
	to, cc := match(p.To), match(p.Cc)
	if len(to)+len(cc) == 0 {
		e.Status, e.Reason = domain.EmailUnmatched, "no user function has any of the recipient addresses"
		return nil
	}
	if p.FromAddress == "" {
		e.Status, e.Reason = domain.EmailFailed, "the mail has no From address"
		return nil
	}

	files := make([]domain.MessageFile, 0, len(p.Attachments))
	for _, att := range p.Attachments {
		digest, size, err := i.blobs.Put(ctx, bytes.NewReader(att.Content))
		if err != nil {
			return fmt.Errorf("storing attachment %q: %w", att.Filename, err)
		}
		files = append(files, domain.MessageFile{
			Filename: att.Filename, ContentType: att.ContentType, Digest: digest, Size: size,
		})
	}
	way, err := i.transmissionWay(ctx)
	if err != nil {
		return err
	}
	m, skipped, err := i.messages.CreateFromEmail(ctx, EmailMessage{
		ScopeID: a.ScopeID, FromAddress: p.FromAddress, FromName: p.FromName, Subject: p.Subject, Text: p.Text,
		Origin: p.FromAddress, TransmissionWayID: way, To: to, CC: cc, Files: files,
	})
	switch {
	case errors.Is(err, domain.ErrChatDisabled):
		e.Status, e.Reason = domain.EmailFailed, "the chat is disabled in the account's scope"
		return nil
	case errors.Is(err, ErrNoReceivers):
		e.Status, e.Reason = domain.EmailFailed, "none of the addressed functions can receive messages: "+strings.Join(skipped, ", ")
		return nil
	case errors.Is(err, domain.ErrInvalid), errors.Is(err, domain.ErrInvalidReference):
		e.Status, e.Reason = domain.EmailFailed, err.Error()
		return nil
	case err != nil:
		return err
	}
	e.MessageID, e.Status = m.ID, domain.EmailImported
	if len(skipped) > 0 {
		e.Status, e.Reason = domain.EmailPartial, "left out, as they cannot receive messages: "+strings.Join(skipped, ", ")
	}
	return nil
}

// transmissionWay returns the ID of the active transmission way named
// emailTransmissionWay, empty if there is none.
func (i *EmailIngest) transmissionWay(ctx context.Context) (string, error) {
	ways, err := i.catalogs.List(ctx, domain.CatalogTransmissionWays, domain.Page{Limit: MaxPageLimit})
	if err != nil {
		return "", fmt.Errorf("loading transmission ways: %w", err)
	}
	for _, w := range ways {
		if strings.EqualFold(strings.TrimSpace(w.Name), emailTransmissionWay) {
			return w.ID, nil
		}
	}
	return "", nil
}

func (i *EmailIngest) logOutcome(a domain.ImapAccount, e domain.InboundEmail) {
	if i.log == nil {
		return
	}
	i.log.Info("imap: mail processed", "account", a.Name, "uid", e.UID, "status", string(e.Status),
		"reason", e.Reason, "message", e.MessageID)
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
