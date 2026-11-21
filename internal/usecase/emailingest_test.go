package usecase

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/mailparse"
)

// The fakes embed their port, so calling a method a test does not expect
// panics.

type memBlobs struct {
	mu    sync.Mutex
	blobs map[string][]byte
}

func (b *memBlobs) Put(_ context.Context, r io.Reader) (string, int64, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return "", 0, err
	}
	sum := sha256.Sum256(data)
	d := hex.EncodeToString(sum[:])
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.blobs == nil {
		b.blobs = map[string][]byte{}
	}
	b.blobs[d] = data
	return d, int64(len(data)), nil
}

type nopCloser struct{ *bytes.Reader }

func (nopCloser) Close() error { return nil }

func (b *memBlobs) Open(_ context.Context, digest string) (io.ReadSeekCloser, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	data, ok := b.blobs[digest]
	if !ok {
		return nil, domain.ErrNotFound
	}
	return nopCloser{bytes.NewReader(data)}, nil
}

type fakeFunctions struct {
	UserFunctionRepository
	fns []domain.UserFunction
}

func (f *fakeFunctions) List(context.Context) ([]domain.UserFunction, error) { return f.fns, nil }

type fakeSettings struct {
	MessageSettingsRepository
	chat bool
}

func (f *fakeSettings) Get(context.Context) (domain.MessageSettings, error) {
	return domain.MessageSettings{GlobalChatEnabled: f.chat}, nil
}

type fakeCatalogs struct {
	CatalogRepository
	ways []domain.CatalogEntry
}

func (f *fakeCatalogs) List(_ context.Context, kind domain.CatalogKind, _ domain.Page) ([]domain.CatalogEntry, error) {
	if kind != domain.CatalogTransmissionWays {
		return nil, fmt.Errorf("unexpected catalog %s", kind)
	}
	return f.ways, nil
}

type fakeMessages struct {
	MessageRepository
	created []domain.Message
}

func (f *fakeMessages) Create(_ context.Context, m domain.Message) (domain.Message, error) {
	m.ID = fmt.Sprintf("00000000-0000-7000-8000-%012d", len(f.created)+1)
	f.created = append(f.created, m)
	return m, nil
}

type fakeAddresses struct {
	FunctionEmailAddressRepository
	list []domain.FunctionEmailAddress
}

func (f *fakeAddresses) List(context.Context) ([]domain.FunctionEmailAddress, error) {
	return f.list, nil
}

type fakeEmails struct {
	InboundEmailRepository
	list []domain.InboundEmail
}

func (f *fakeEmails) FindByUID(_ context.Context, account string, validity, uid uint32) (domain.InboundEmail, bool, error) {
	for _, e := range f.list {
		if e.AccountID == account && e.UIDValidity == validity && e.UID == uid {
			return e, true, nil
		}
	}
	return domain.InboundEmail{}, false, nil
}

func (f *fakeEmails) Create(_ context.Context, e domain.InboundEmail) (domain.InboundEmail, error) {
	e.ID = fmt.Sprintf("e%d", len(f.list)+1)
	f.list = append(f.list, e)
	return e, nil
}

func (f *fakeEmails) Update(_ context.Context, id string, fn func(*domain.InboundEmail) error) (domain.InboundEmail, error) {
	i := slices.IndexFunc(f.list, func(e domain.InboundEmail) bool { return e.ID == id })
	if i < 0 {
		return domain.InboundEmail{}, domain.ErrNotFound
	}
	e := f.list[i]
	if err := fn(&e); err != nil {
		return domain.InboundEmail{}, err
	}
	f.list[i] = e
	return e, nil
}

const (
	fnELW  = "00000000-0000-7000-8000-00000000000a"
	fnEL   = "00000000-0000-7000-8000-00000000000b"
	fnMute = "00000000-0000-7000-8000-00000000000c"
	fnLog  = "00000000-0000-7000-8000-00000000000d"
	wayID  = "00000000-0000-7000-8000-0000000000ee"
)

type ingestEnv struct {
	ingest   *EmailIngest
	messages *fakeMessages
	emails   *fakeEmails
	address  *fakeAddresses
	settings *fakeSettings
	blobs    *memBlobs
}

func newIngestEnv() ingestEnv {
	fns := &fakeFunctions{fns: []domain.UserFunction{
		{ID: fnEL, Name: "Einsatzleitung", CanReceiveMessages: true},
		{ID: fnELW, Name: "ELW 1", CanReceiveMessages: true},
		{ID: fnLog, Name: "Protokoll", CanReceiveMessages: true, AlwaysCC: true},
		{ID: fnMute, Name: "Stumm"},
	}}
	settings := &fakeSettings{chat: true}
	msgs := &fakeMessages{}
	svc := NewMessageService(msgs, nil, settings, &fakeCatalogs{}, fns)
	addresses := &fakeAddresses{list: []domain.FunctionEmailAddress{
		{FunctionID: fnELW, Address: "elw1@example.org"},
		{FunctionID: fnEL, Address: "el@example.org"},
		{FunctionID: fnMute, Address: "info@example.org"},
	}}
	emails := &fakeEmails{}
	blobs := &memBlobs{}
	ing := NewEmailIngest(EmailIngestDeps{
		Blobs: blobs, Parser: mailparse.New(), Addresses: addresses, Emails: emails, Messages: svc,
		Catalogs: &fakeCatalogs{ways: []domain.CatalogEntry{{ID: wayID, Name: "email"}}}, MaxBytes: 1 << 20,
	})
	return ingestEnv{ingest: ing, messages: msgs, emails: emails, address: addresses, settings: settings, blobs: blobs}
}

func rawMail(headers, body string) []byte {
	return []byte(strings.ReplaceAll(headers+"\n\n"+body, "\n", "\r\n"))
}

var testAccount = domain.ImapAccount{ID: "acc", Name: "Leitstelle"}

func TestIngestImportsToAndCC(t *testing.T) {
	env := newIngestEnv()
	raw := rawMail("From: Leitstelle <ls@example.org>\nTo: elw1@example.org, el@example.org\nCc: el@example.org, other@example.org\n"+
		"Subject: Lage\nMIME-Version: 1.0\nContent-Type: multipart/mixed; boundary=b",
		"--b\nContent-Type: text/plain\n\nHallo\n--b\nContent-Type: text/csv\nContent-Disposition: attachment; filename=a.csv\n\nx,y\n--b--")
	e, err := env.ingest.Ingest(t.Context(), testAccount, 7, 42, raw)
	if err != nil {
		t.Fatal(err)
	}
	if e.Status != domain.EmailImported || e.MessageID == "" || e.UID != 42 || e.UIDValidity != 7 || e.RawDigest == "" {
		t.Fatalf("logged %+v", e)
	}
	m := env.messages.created[0]
	if m.SenderKind != domain.MessageFromEmail || m.SenderAddress != "ls@example.org" || m.SenderFunctionName != "Leitstelle" {
		t.Errorf("sender %q %q %q", m.SenderKind, m.SenderAddress, m.SenderFunctionName)
	}
	if m.Priority != domain.MessagePriorityLowest || m.Subject != "Lage" || m.Text != "Hallo" || m.Origin != "ls@example.org" {
		t.Errorf("message %d %q %q %q", m.Priority, m.Subject, m.Text, m.Origin)
	}
	if m.TransmissionWayID != wayID {
		t.Errorf("transmission way %q", m.TransmissionWayID)
	}
	var got []string
	for _, r := range m.Receivers {
		got = append(got, string(r.Kind)+":"+r.FunctionName)
	}
	// el is in To and Cc: a To receiver; the always-CC function is added.
	if want := []string{"to:ELW 1", "to:Einsatzleitung", "cc:Protokoll"}; !slices.Equal(got, want) {
		t.Errorf("receivers %v, want %v", got, want)
	}
	if len(m.Files) != 1 || m.Files[0].Filename != "a.csv" || m.Files[0].Digest == "" {
		t.Errorf("files %+v", m.Files)
	}

	// Fetched again after a crash: logged once.
	again, err := env.ingest.Ingest(t.Context(), testAccount, 7, 42, raw)
	if err != nil || again.ID != e.ID || len(env.messages.created) != 1 {
		t.Fatalf("second ingest %+v, %v; %d messages", again, err, len(env.messages.created))
	}
}

func TestIngestPartialUnmatchedFailed(t *testing.T) {
	env := newIngestEnv()
	partial, err := env.ingest.Ingest(t.Context(), testAccount, 1, 1,
		rawMail("From: a@example.org\nTo: info@example.org\nCc: elw1@example.org\nSubject: x", "Text"))
	if err != nil {
		t.Fatal(err)
	}
	if partial.Status != domain.EmailPartial || !strings.Contains(partial.Reason, "Stumm") {
		t.Errorf("partial %q %q", partial.Status, partial.Reason)
	}

	unmatched, err := env.ingest.Ingest(t.Context(), testAccount, 1, 2, rawMail("From: a@example.org\nTo: nobody@example.org", "Text"))
	if err != nil {
		t.Fatal(err)
	}
	if unmatched.Status != domain.EmailUnmatched || unmatched.MessageID != "" {
		t.Errorf("unmatched %q", unmatched.Status)
	}

	none, err := env.ingest.Ingest(t.Context(), testAccount, 1, 3, rawMail("From: a@example.org\nTo: info@example.org", "Text"))
	if err != nil {
		t.Fatal(err)
	}
	if none.Status != domain.EmailFailed || !strings.Contains(none.Reason, "Stumm") {
		t.Errorf("only an unreachable function: %q %q", none.Status, none.Reason)
	}

	env.settings.chat = false
	off, err := env.ingest.Ingest(t.Context(), testAccount, 1, 4, rawMail("From: a@example.org\nTo: elw1@example.org", "Text"))
	if err != nil {
		t.Fatal(err)
	}
	if off.Status != domain.EmailFailed || !strings.Contains(off.Reason, "chat is disabled") {
		t.Errorf("chat off: %q %q", off.Status, off.Reason)
	}

	big, err := env.ingest.Ingest(t.Context(), testAccount, 1, 5, bytes.Repeat([]byte("x"), 2<<20))
	if err != nil {
		t.Fatal(err)
	}
	if big.Status != domain.EmailTooLarge || big.RawDigest != "" {
		t.Errorf("too large: %q", big.Status)
	}
	if len(env.messages.created) != 1 {
		t.Errorf("%d messages, want 1 (the partial one)", len(env.messages.created))
	}
}

func TestIngestRetry(t *testing.T) {
	env := newIngestEnv()
	e, err := env.ingest.Ingest(t.Context(), testAccount, 1, 1, rawMail("From: a@example.org\nTo: new@example.org", "Text"))
	if err != nil || e.Status != domain.EmailUnmatched {
		t.Fatalf("%+v %v", e, err)
	}
	env.address.list = append(env.address.list, domain.FunctionEmailAddress{FunctionID: fnELW, Address: "new@example.org"})
	out, err := env.ingest.Retry(t.Context(), testAccount, e)
	if err != nil {
		t.Fatal(err)
	}
	if out.Status != domain.EmailImported || out.MessageID == "" || out.Reason != "" {
		t.Errorf("retried %+v", out)
	}
	if _, err := env.ingest.Retry(t.Context(), testAccount, out); err == nil {
		t.Error("retried an imported mail")
	}
}

func TestIngestEmptyTextAndLongSubject(t *testing.T) {
	env := newIngestEnv()
	subject := strings.Repeat("s", domain.MaxMessageSubjectLength+10)
	if _, err := env.ingest.Ingest(t.Context(), testAccount, 1, 1,
		rawMail("From: a@example.org\nTo: elw1@example.org\nSubject: "+subject, "")); err != nil {
		t.Fatal(err)
	}
	m := env.messages.created[0]
	if m.Text != "(no text)" || len([]rune(m.Subject)) != domain.MaxMessageSubjectLength {
		t.Errorf("text %q, subject of %d", m.Text, len([]rune(m.Subject)))
	}
}
