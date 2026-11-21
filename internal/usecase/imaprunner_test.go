package usecase

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

type fakeBox struct{}

func (fakeBox) KeyID() string { return "k" }
func (fakeBox) Seal(p []byte, _ string) (domain.SealedSecret, error) {
	return domain.SealedSecret{KeyID: "k", Ciphertext: p}, nil
}

func (fakeBox) Open(s domain.SealedSecret, _ string) ([]byte, error) { return s.Ciphertext, nil }

type fakeAccounts struct {
	ImapAccountRepository
	account   domain.ImapAccount
	saved     []domain.ImapAccountState
	connected []bool
}

func (f *fakeAccounts) Get(context.Context, string) (domain.ImapAccount, error) {
	return f.account, nil
}

func (f *fakeAccounts) Password(context.Context, string) (domain.SealedSecret, bool, error) {
	return domain.SealedSecret{KeyID: "k", Ciphertext: []byte("pw")}, true, nil
}

func (f *fakeAccounts) SaveProgress(_ context.Context, _ string, st domain.ImapAccountState) error {
	f.saved = append(f.saved, st)
	f.account.State = st
	return nil
}

func (f *fakeAccounts) SetConnection(_ context.Context, _ string, connected bool, _ string) error {
	f.connected = append(f.connected, connected)
	return nil
}

type fakeMail struct {
	uid     uint32
	arrived time.Time
	raw     []byte
	seen    bool
}

// fakeConn is a folder; Wait ends the session after waits rounds.
type fakeConn struct {
	validity uint32
	mails    []*fakeMail
	waits    int
	password string
}

var errSessionOver = errors.New("session over")

func (c *fakeConn) Dial(_ context.Context, cfg ImapConfig) (ImapConn, error) {
	c.password = cfg.Password
	return c, nil
}

func (c *fakeConn) Select(context.Context, string) (ImapMailbox, error) {
	next := uint32(1)
	if n := len(c.mails); n > 0 {
		next = c.mails[n-1].uid + 1
	}
	return ImapMailbox{UIDValidity: c.validity, UIDNext: next, Messages: uint32(len(c.mails))}, nil //nolint:gosec // small test
}

func (c *fakeConn) FirstUIDSince(_ context.Context, since time.Time) (uint32, bool, error) {
	for _, m := range c.mails {
		if !m.arrived.Before(since) {
			return m.uid, true, nil
		}
	}
	return 0, false, nil
}

func (c *fakeConn) UIDsAfter(_ context.Context, uid uint32) ([]uint32, error) {
	var out []uint32
	for _, m := range c.mails {
		if m.uid > uid {
			out = append(out, m.uid)
		}
	}
	return out, nil
}

func (c *fakeConn) mail(uid uint32) *fakeMail {
	i := slices.IndexFunc(c.mails, func(m *fakeMail) bool { return m.uid == uid })
	return c.mails[i]
}

func (c *fakeConn) Size(_ context.Context, uid uint32) (int64, error) {
	return int64(len(c.mail(uid).raw)), nil
}

func (c *fakeConn) Fetch(_ context.Context, uid uint32) ([]byte, error) { return c.mail(uid).raw, nil }

func (c *fakeConn) MarkSeen(_ context.Context, uid uint32) error {
	c.mail(uid).seen = true
	return nil
}
func (c *fakeConn) CanIdle() bool { return true }
func (c *fakeConn) Wait(context.Context, time.Duration) error {
	c.waits--
	if c.waits < 0 {
		return errSessionOver
	}
	return nil
}
func (c *fakeConn) Close() error { return nil }

func newRunnerEnv(t *testing.T, conn *fakeConn, state domain.ImapAccountState) (*ImapRunner, *fakeAccounts, ingestEnv) {
	t.Helper()
	env := newIngestEnv()
	accounts := &fakeAccounts{account: domain.ImapAccount{
		ID: "acc", Name: "Leitstelle", Enabled: true, Folder: "INBOX", PollInterval: time.Minute, State: state,
	}}
	r := NewImapRunner(ImapRunnerDeps{
		Accounts: accounts, Box: fakeBox{}, Dialer: conn, Ingest: env.ingest, Changes: NewChangeFeed(),
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	return r, accounts, env
}

func TestRunnerBaselineImportsOnlyNewMail(t *testing.T) {
	base := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	matched := rawMail("From: a@example.org\nTo: elw1@example.org", "Neu")
	conn := &fakeConn{validity: 5, mails: []*fakeMail{
		{uid: 1, arrived: base.Add(-time.Hour), raw: matched},
		{uid: 2, arrived: base.Add(-time.Minute), raw: matched},
		{uid: 3, arrived: base.Add(time.Minute), raw: matched},
		{uid: 4, arrived: base.Add(2 * time.Minute), raw: rawMail("From: a@example.org\nTo: nobody@example.org", "x")},
	}}
	r, accounts, env := newRunnerEnv(t, conn, domain.ImapAccountState{Folder: "INBOX", BaselineAt: base})
	ctx := domain.WithActor(t.Context(), domain.SystemActor)
	if err := r.session(ctx, accounts.account, r.log); !errors.Is(err, errSessionOver) {
		t.Fatalf("session = %v", err)
	}
	if conn.password != "pw" {
		t.Errorf("logged in with %q", conn.password)
	}
	if got := len(env.messages.created); got != 1 {
		t.Fatalf("%d messages, want 1 (mail 3)", got)
	}
	if conn.mails[0].seen || conn.mails[1].seen || !conn.mails[2].seen || conn.mails[3].seen {
		t.Errorf("seen: %v %v %v %v", conn.mails[0].seen, conn.mails[1].seen, conn.mails[2].seen, conn.mails[3].seen)
	}
	st := accounts.account.State
	if st.LastUID == nil || *st.LastUID != 4 || st.UIDValidity == nil || *st.UIDValidity != 5 {
		t.Errorf("state %+v", st)
	}
	if len(env.emails.list) != 2 || env.emails.list[1].Status != domain.EmailUnmatched {
		t.Errorf("log %+v", env.emails.list)
	}
	if !slices.Equal(accounts.connected, []bool{true}) {
		t.Errorf("connection %v", accounts.connected)
	}

	// The next session continues after mail 4; a new one arrives.
	conn.mails = append(conn.mails, &fakeMail{uid: 5, arrived: base.Add(time.Hour), raw: matched})
	conn.waits = 0
	if err := r.session(ctx, accounts.account, r.log); !errors.Is(err, errSessionOver) {
		t.Fatalf("session = %v", err)
	}
	if got := len(env.messages.created); got != 2 || !conn.mails[4].seen {
		t.Errorf("%d messages after the second session", got)
	}
}

func TestRunnerNewUIDValidityStartsAfterLastFetch(t *testing.T) {
	lastFetch := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	old, last := uint32(1), uint32(99)
	matched := rawMail("From: a@example.org\nTo: elw1@example.org", "x")
	conn := &fakeConn{validity: 2, mails: []*fakeMail{
		{uid: 1, arrived: lastFetch.Add(-time.Minute), raw: matched},
		{uid: 2, arrived: lastFetch.Add(time.Minute), raw: matched},
	}}
	r, accounts, env := newRunnerEnv(t, conn, domain.ImapAccountState{
		Folder: "INBOX", BaselineAt: lastFetch.Add(-24 * time.Hour), UIDValidity: &old, LastUID: &last, LastFetchAt: &lastFetch,
	})
	ctx := domain.WithActor(t.Context(), domain.SystemActor)
	if err := r.session(ctx, accounts.account, r.log); !errors.Is(err, errSessionOver) {
		t.Fatalf("session = %v", err)
	}
	if len(env.messages.created) != 1 || !conn.mails[1].seen || conn.mails[0].seen {
		t.Errorf("%d messages", len(env.messages.created))
	}
}

func TestRunnerConnections(t *testing.T) {
	r, _, _ := newRunnerEnv(t, &fakeConn{}, domain.ImapAccountState{})
	since := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	r.setConnections([]domain.ImapAccount{
		{Name: "a", Enabled: true, State: domain.ImapAccountState{Connected: true, ConnectedSince: &since}},
		{Name: "b", Enabled: true, State: domain.ImapAccountState{LastError: "dial tcp 10.0.0.1: refused"}},
		{Name: "c", Enabled: false},
		{Name: "d", Enabled: true},
	})
	got := r.Connections()
	if len(got) != 3 || got[0].State != domain.ConnectionUp || !got[0].Since.Equal(since) ||
		got[1].State != domain.ConnectionDown || got[1].Error != "unreachable" || got[2].State != domain.ConnectionPending {
		t.Errorf("connections %+v", got)
	}
}
