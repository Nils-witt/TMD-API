package postgres_test

import (
	"bytes"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/blobfs"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/mailparse"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/postgres"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/secretbox"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

func TestImapAccountRepository(t *testing.T) {
	t.Parallel()
	s := newServices(t)
	repo := postgres.NewImapAccountRepository(s.pool)
	ctx := asActor(t, "alice")

	north := must[domain.CatalogEntry](t)(s.scopes.Create(ctx, "North"))
	a := must[domain.ImapAccount](t)(repo.Create(ctx, domain.ImapAccount{
		Name: "Leitstelle", Host: "imap.example.org", Port: 993, TLSMode: domain.ImapTLS, Username: "ls",
		Folder: "INBOX", PollInterval: time.Minute, ScopeID: north.ID,
	}))
	if a.PasswordSet || a.Enabled || a.State.Folder != "INBOX" || a.State.LastUID != nil || a.CreatedBy != "alice" {
		t.Fatalf("created %+v", a)
	}
	if _, err := repo.Create(ctx, domain.ImapAccount{
		Name: "leitstelle", Host: "h", Port: 1, TLSMode: domain.ImapTLS, Username: "u", Folder: "INBOX", PollInterval: time.Minute,
	}); err == nil {
		t.Fatal("duplicate name accepted")
	}

	box, err := secretbox.New(bytes.Repeat([]byte{1}, secretbox.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	svc := usecase.NewImapAccountService(repo, box, nil)
	a = must[domain.ImapAccount](t)(svc.SetPassword(ctx, a.ID, "geheim"))
	if !a.PasswordSet || a.PasswordUpdatedAt.IsZero() {
		t.Fatalf("password not set: %+v", a)
	}
	sealed, ok, err := repo.Password(ctx, a.ID)
	if err != nil || !ok || bytes.Contains(sealed.Ciphertext, []byte("geheim")) {
		t.Fatalf("stored password %+v %v %v", sealed, ok, err)
	}
	if ids := must[[]string](t)(repo.PasswordKeyIDs(ctx)); len(ids) != 1 || ids[0] != box.KeyID() {
		t.Fatalf("key ids %v", ids)
	}
	if err := usecase.CheckSecretKey(ctx, repo, box); err != nil {
		t.Fatal(err)
	}
	if err := usecase.CheckSecretKey(ctx, repo, nil); err == nil {
		t.Fatal("missing key accepted")
	}
	other, _ := secretbox.New(bytes.Repeat([]byte{2}, secretbox.KeySize))
	if err := usecase.CheckSecretKey(ctx, repo, other); err == nil {
		t.Fatal("other key accepted")
	}

	// Progress and connection, then enabling starts over.
	v, last := uint32(9), uint32(41)
	if err := repo.SaveProgress(ctx, a.ID, domain.ImapAccountState{
		Folder: "INBOX", BaselineAt: a.State.BaselineAt, UIDValidity: &v, LastUID: &last,
	}); err != nil {
		t.Fatal(err)
	}
	if err := repo.SetConnection(ctx, a.ID, true, ""); err != nil {
		t.Fatal(err)
	}
	got := must[domain.ImapAccount](t)(repo.Get(ctx, a.ID))
	if !got.State.Connected || got.State.ConnectedSince == nil || *got.State.LastUID != 41 || *got.State.UIDValidity != 9 {
		t.Fatalf("state %+v", got.State)
	}
	got = must[domain.ImapAccount](t)(repo.Update(ctx, a.ID, func(a *domain.ImapAccount) error {
		a.Enabled = true
		return nil
	}))
	if got.State.LastUID != nil || got.State.UIDValidity != nil || !got.State.BaselineAt.After(a.State.BaselineAt) {
		t.Fatalf("enabling kept the progress: %+v", got.State)
	}

	// The audit log never sees the password.
	var n int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM audit_log WHERE changes::text LIKE '%geheim%' OR changes::text LIKE '%ciphertext%'`).
		Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("%d audit entries mention the password", n)
	}

	must[struct{}](t)(struct{}{}, repo.Delete(ctx, a.ID))
	if _, ok, _ := repo.Password(ctx, a.ID); ok {
		t.Fatal("password kept after delete")
	}
	if list := must[[]domain.ImapAccount](t)(repo.List(ctx)); len(list) != 0 {
		t.Fatalf("listed %d after delete", len(list))
	}
}

func TestFunctionEmailAddressesAndIngest(t *testing.T) {
	t.Parallel()
	s := newServices(t)
	ctx := asActor(t, "alice")
	functions := postgres.NewUserFunctionRepository(s.pool)
	addresses := postgres.NewFunctionEmailAddressRepository(s.pool)
	settings := postgres.NewMessageSettingsRepository(s.pool)
	catalogs := postgres.NewCatalogRepository(s.pool)
	messages := postgres.NewMessageRepository(s.pool)
	emails := postgres.NewInboundEmailRepository(s.pool)
	accounts := postgres.NewImapAccountRepository(s.pool)

	elw := must[domain.UserFunction](t)(functions.Create(ctx, domain.UserFunction{Name: "ELW 1", CanReceiveMessages: true}))
	gone := must[domain.UserFunction](t)(functions.Create(ctx, domain.UserFunction{Name: "Gone", CanReceiveMessages: true}))
	addrSvc := usecase.NewFunctionEmailAddressService(addresses, functions)
	must[domain.FunctionEmailAddress](t)(addrSvc.Create(ctx, domain.FunctionEmailAddress{FunctionID: elw.ID, Address: "ELW1@Example.org"}))
	if _, err := addrSvc.Create(ctx, domain.FunctionEmailAddress{FunctionID: gone.ID, Address: "elw1@example.org"}); err == nil {
		t.Fatal("duplicate address accepted")
	}
	if _, err := addrSvc.Create(ctx, domain.FunctionEmailAddress{FunctionID: gone.ID, Address: "Gone <g@example.org>"}); err == nil {
		t.Fatal("address with a name accepted")
	}
	must[domain.FunctionEmailAddress](t)(addrSvc.Create(ctx, domain.FunctionEmailAddress{FunctionID: gone.ID, Address: "gone@example.org"}))
	must[struct{}](t)(struct{}{}, functions.Delete(ctx, gone.ID))
	list := must[[]domain.FunctionEmailAddress](t)(addrSvc.List(ctx))
	if len(list) != 1 || list[0].Address != "elw1@example.org" || list[0].FunctionName != "ELW 1" {
		t.Fatalf("addresses %+v", list)
	}
	// The deleted function's address is free again.
	must[domain.FunctionEmailAddress](t)(addrSvc.Create(ctx, domain.FunctionEmailAddress{FunctionID: elw.ID, Address: "gone@example.org"}))

	must[domain.MessageSettings](t)(settings.Update(ctx, func(m *domain.MessageSettings) error {
		m.GlobalChatEnabled = true
		return nil
	}))
	acc := must[domain.ImapAccount](t)(accounts.Create(ctx, domain.ImapAccount{
		Name: "LS", Host: "h", Port: 993, TLSMode: domain.ImapTLS, Username: "u", Folder: "INBOX", PollInterval: time.Minute,
	}))
	blobs, err := blobfs.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = blobs.Close() })
	msgSvc := usecase.NewMessageService(messages, postgres.NewMessageTagRepository(s.pool), settings, catalogs, functions)
	msgSvc.SetEmailSources(emails, blobs)
	ingest := usecase.NewEmailIngest(usecase.EmailIngestDeps{
		Blobs: blobs, Parser: mailparse.New(), Addresses: addresses, Emails: emails, Messages: msgSvc,
		Catalogs: catalogs, MaxBytes: 1 << 20, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	raw := []byte(strings.ReplaceAll(`From: "Leitstelle" <ls@example.org>
To: elw1@example.org
Subject: Lage
MIME-Version: 1.0
Content-Type: multipart/mixed; boundary=b

--b
Content-Type: text/plain

Bitte melden.
--b
Content-Type: application/pdf
Content-Disposition: attachment; filename=lage.pdf

%PDF
--b--`, "\n", "\r\n"))
	sys := domain.WithActor(t.Context(), domain.SystemActor)
	e := must[domain.InboundEmail](t)(ingest.Ingest(sys, acc, 3, 17, raw))
	if e.Status != domain.EmailImported || e.MessageID == "" || e.Subject != "Lage" || e.To[0] != "elw1@example.org" {
		t.Fatalf("logged %+v", e)
	}
	m := must[domain.Message](t)(messages.Get(ctx, e.MessageID))
	if m.SenderKind != domain.MessageFromEmail || m.SenderFunctionID != "" || m.SenderAddress != "ls@example.org" ||
		m.Subject != "Lage" || !m.HasEmail || len(m.Files) != 1 || m.Files[0].Filename != "lage.pdf" ||
		m.TransmissionWayName != "Email" || m.Priority != 4 || m.CreatedBy != domain.SystemActor {
		t.Fatalf("message %+v", m)
	}
	if found, ok := mustFound(t)(emails.FindByUID(ctx, acc.ID, 3, 17)); !ok || found.ID != e.ID {
		t.Fatal("not found by UID")
	}
	if byMsg := must[domain.InboundEmail](t)(emails.ByMessage(ctx, m.ID)); byMsg.ID != e.ID {
		t.Fatal("not found by message")
	}
	page := must[[]domain.InboundEmail](t)(emails.List(ctx, domain.InboundEmailFilter{AccountID: acc.ID, Status: domain.EmailImported, Page: domain.Page{Limit: 10}}))
	if len(page) != 1 {
		t.Fatalf("log %d", len(page))
	}

	// The receiver reads the message, its file and its .eml.
	read := domain.WithSession(domain.WithPermissions(ctx, domain.NewPermissionSet(domain.PermissionMessagesView)),
		domain.Session{FunctionID: elw.ID, FunctionName: elw.Name})
	f, content, err := msgSvc.OpenFile(read, m.ID, m.Files[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(content)
	_ = content.Close()
	if f.ContentType != "application/pdf" || string(body) != "%PDF" {
		t.Fatalf("file %+v %q", f, body)
	}
	_, eml, err := msgSvc.OpenEmail(read, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	rawBack, _ := io.ReadAll(eml)
	_ = eml.Close()
	if !bytes.Equal(rawBack, raw) {
		t.Fatal(".eml differs")
	}

	// An unmatched mail is retried once its address exists.
	un := must[domain.InboundEmail](t)(ingest.Ingest(sys, acc, 3, 18,
		[]byte("From: x@example.org\r\nTo: later@example.org\r\n\r\nHi")))
	if un.Status != domain.EmailUnmatched {
		t.Fatalf("status %s", un.Status)
	}
	must[domain.FunctionEmailAddress](t)(addrSvc.Create(ctx, domain.FunctionEmailAddress{FunctionID: elw.ID, Address: "later@example.org"}))
	retry := usecase.NewInboundEmailService(emails, accounts, blobs, ingest)
	done := must[domain.InboundEmail](t)(retry.Retry(ctx, acc.ID, un.ID))
	if done.Status != domain.EmailImported || done.MessageID == "" || done.UpdatedBy != "alice" {
		t.Fatalf("retried %+v", done)
	}
}

func mustFound(t *testing.T) func(domain.InboundEmail, bool, error) (domain.InboundEmail, bool) {
	t.Helper()
	return func(e domain.InboundEmail, ok bool, err error) (domain.InboundEmail, bool) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return e, ok
	}
}
