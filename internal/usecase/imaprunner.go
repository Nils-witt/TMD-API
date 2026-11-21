package usecase

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// LeaseImapPrefix starts the lease name of each IMAP account's fetcher,
// followed by the account's ID.
const LeaseImapPrefix = "imap:"

// ImapAccountsChangeType is the entity type announced when IMAP accounts or
// their state change.
const ImapAccountsChangeType = "imap_accounts"

const (
	// imapResync is how often the runner rereads the accounts even without
	// a change announced.
	imapResync = time.Minute
	// imapIdleMax bounds one IDLE wait; the folder is checked after it.
	imapIdleMax = 25 * time.Minute
	// imapBackoffMin and imapBackoffMax bound the wait before reconnecting.
	imapBackoffMin = 5 * time.Second
	imapBackoffMax = 5 * time.Minute
	// imapStableSession is how long a session must have lasted for the next
	// reconnect to start at imapBackoffMin again.
	imapStableSession = time.Minute
	// imapStopTimeout bounds recording that a stopped fetcher disconnected.
	imapStopTimeout = 5 * time.Second
)

// ImapRunner fetches the mail of the enabled IMAP accounts. Every instance
// runs one; each account is fetched by the instance holding its lease
// (LeaseImapPrefix + ID), so by one at a time. A fetcher restarts when its
// account changes and stops when the account is disabled or deleted.
type ImapRunner struct {
	accounts   ImapAccountRepository
	box        SecretBox
	dialer     ImapDialer
	ingest     *EmailIngest
	changes    *ChangeFeed
	leases     LeaseManager
	leaseRetry time.Duration
	log        *slog.Logger
	now        func() time.Time

	mu    sync.RWMutex
	conns []domain.ServiceConnection
}

// ImapRunnerDeps are the dependencies of an ImapRunner.
type ImapRunnerDeps struct {
	Accounts ImapAccountRepository
	// Box opens the passwords; nil without SECRET_ENCRYPTION_KEY, so no
	// account can log in.
	Box    SecretBox
	Dialer ImapDialer
	Ingest *EmailIngest
	// Changes announces account changes (and receives connection changes).
	Changes *ChangeFeed
	Leases  LeaseManager
	// LeaseRetry is how often a lease held by another instance is tried.
	LeaseRetry time.Duration
	Log        *slog.Logger
}

// NewImapRunner creates an ImapRunner.
func NewImapRunner(d ImapRunnerDeps) *ImapRunner {
	return &ImapRunner{
		accounts: d.Accounts, box: d.Box, dialer: d.Dialer, ingest: d.Ingest, changes: d.Changes,
		leases: d.Leases, leaseRetry: d.LeaseRetry, log: d.Log, now: time.Now,
	}
}

// fetcher is a running account fetcher.
type fetcher struct {
	version string
	cancel  context.CancelFunc
	done    chan struct{}
}

// accountVersion changes whenever a fetcher must restart for a: when the
// account or its password changed.
func accountVersion(a domain.ImapAccount) string {
	return a.UpdatedAt.UTC().Format(time.RFC3339Nano) + "|" + a.PasswordUpdatedAt.UTC().Format(time.RFC3339Nano)
}

// Run follows the accounts until ctx is done. It is meant to run in its own
// goroutine.
func (r *ImapRunner) Run(ctx context.Context) {
	sub := r.changes.Subscribe()
	defer sub.Close()
	ticker := time.NewTicker(imapResync)
	defer ticker.Stop()
	running := map[string]*fetcher{}
	defer func() {
		for _, f := range running {
			f.cancel()
		}
		for _, f := range running {
			<-f.done
		}
	}()
	for {
		r.sync(ctx, running)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-sub.Ready():
			if types, resync := sub.Take(); !resync && !slices.Contains(types, ImapAccountsChangeType) {
				continue
			}
		}
	}
}

// sync starts, restarts and stops the fetchers to match the accounts.
func (r *ImapRunner) sync(ctx context.Context, running map[string]*fetcher) {
	list, err := r.accounts.List(ctx)
	if err != nil {
		if ctx.Err() == nil {
			r.log.Warn("imap: listing accounts", "error", err)
		}
		return
	}
	r.setConnections(list)
	want := map[string]domain.ImapAccount{}
	for _, a := range list {
		if a.Enabled {
			want[a.ID] = a
		}
	}
	for id, f := range running {
		if a, ok := want[id]; !ok || accountVersion(a) != f.version {
			f.cancel()
			<-f.done
			delete(running, id)
		}
	}
	for id, a := range want {
		if _, ok := running[id]; ok {
			continue
		}
		fctx, cancel := context.WithCancel(ctx)
		f := &fetcher{version: accountVersion(a), cancel: cancel, done: make(chan struct{})}
		running[id] = f
		log := r.log.With("imap_account", a.Name)
		go func() {
			defer close(f.done)
			RunExclusive(fctx, r.leases, LeaseImapPrefix+id, r.leaseRetry, log, func(ctx context.Context) {
				r.fetch(ctx, a, log)
			})
		}()
	}
}

// setConnections keeps the accounts' connections for Connections and
// announces a change.
func (r *ImapRunner) setConnections(list []domain.ImapAccount) {
	conns := make([]domain.ServiceConnection, 0, len(list))
	for _, a := range list {
		if !a.Enabled {
			continue
		}
		c := domain.ServiceConnection{Service: "imap:" + a.Name, State: domain.ConnectionPending, Since: a.UpdatedAt.UTC()}
		switch {
		case a.State.Connected:
			c.State = domain.ConnectionUp
			if a.State.ConnectedSince != nil {
				c.Since = a.State.ConnectedSince.UTC()
			}
		case a.State.LastError != "":
			// The error itself may name internal hosts; the account's page
			// shows it to the account managers.
			c.State, c.Error = domain.ConnectionDown, "unreachable"
		}
		conns = append(conns, c)
	}
	r.mu.Lock()
	changed := !slices.Equal(conns, r.conns)
	r.conns = conns
	r.mu.Unlock()
	if changed {
		r.changes.Publish(ConnectionsChangeType)
	}
}

// Connections returns the enabled accounts' connections, by account name,
// as the fetching instances last recorded them.
func (r *ImapRunner) Connections() []domain.ServiceConnection {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return slices.Clone(r.conns)
}

// fetch imports the mail of a while ctx lasts, reconnecting with backoff.
func (r *ImapRunner) fetch(ctx context.Context, a domain.ImapAccount, log *slog.Logger) {
	ctx = domain.WithActor(ctx, domain.SystemActor)
	defer func() {
		stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), imapStopTimeout)
		defer cancel()
		if err := r.accounts.SetConnection(stopCtx, a.ID, false, ""); err != nil {
			log.Warn("imap: recording disconnect", "error", err)
		}
	}()
	backoff := imapBackoffMin
	for ctx.Err() == nil {
		started := r.now()
		err := r.session(ctx, a, log)
		if ctx.Err() != nil {
			return
		}
		if r.now().Sub(started) > imapStableSession {
			backoff = imapBackoffMin
		}
		log.Warn("imap: session ended", "error", err, "retry_in", backoff)
		if err := r.accounts.SetConnection(ctx, a.ID, false, errorText(err)); err != nil {
			log.Warn("imap: recording connection error", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, imapBackoffMax)
	}
}

// maxErrorText bounds the error recorded on an account.
const maxErrorText = 500

func errorText(err error) string {
	if err == nil {
		return "the connection closed"
	}
	return truncateRunes(err.Error(), maxErrorText)
}

// session logs in to a, imports the mail that arrived since the last
// session and then waits for new mail, until an error or ctx ends it.
func (r *ImapRunner) session(ctx context.Context, a domain.ImapAccount, log *slog.Logger) error {
	cfg, err := imapConfig(ctx, r.accounts, r.box, a)
	if err != nil {
		return err
	}
	conn, err := r.dialer.Dial(ctx, cfg)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	mbox, err := conn.Select(ctx, a.Folder)
	if err != nil {
		return err
	}
	cur, err := r.accounts.Get(ctx, a.ID)
	if err != nil {
		return fmt.Errorf("loading the account: %w", err)
	}
	st, err := r.baseline(ctx, conn, a, cur.State, mbox)
	if err != nil {
		return err
	}
	if err := r.accounts.SetConnection(ctx, a.ID, true, ""); err != nil {
		return fmt.Errorf("recording the connection: %w", err)
	}
	log.Info("imap: connected", "folder", a.Folder, "idle", conn.CanIdle(), "last_uid", *st.LastUID)
	wait := a.PollInterval
	if conn.CanIdle() {
		wait = imapIdleMax
	}
	for {
		if err := r.importNew(ctx, conn, a, &st); err != nil {
			return err
		}
		if err := conn.Wait(ctx, wait); err != nil {
			return err
		}
	}
}

// baseline returns the state to continue from. Without a last UID, or after
// the folder's UIDVALIDITY changed, it starts after the last mail that
// arrived before the baseline (or, for a new UIDVALIDITY, the last fetch).
func (r *ImapRunner) baseline(ctx context.Context, conn ImapConn, a domain.ImapAccount, st domain.ImapAccountState,
	mbox ImapMailbox,
) (domain.ImapAccountState, error) {
	if st.Folder == a.Folder && st.LastUID != nil && st.UIDValidity != nil && *st.UIDValidity == mbox.UIDValidity {
		return st, nil
	}
	since := st.BaselineAt
	if st.Folder == a.Folder && st.UIDValidity != nil && *st.UIDValidity != mbox.UIDValidity && st.LastFetchAt != nil {
		since = *st.LastFetchAt
	}
	last := mbox.UIDNext - 1
	if mbox.UIDNext == 0 {
		last = 0
	}
	first, ok, err := conn.FirstUIDSince(ctx, since)
	if err != nil {
		return st, err
	}
	if ok {
		last = first - 1
	}
	validity := mbox.UIDValidity
	st = domain.ImapAccountState{
		Folder: a.Folder, BaselineAt: since, UIDValidity: &validity, LastUID: &last, LastFetchAt: st.LastFetchAt,
	}
	if err := r.accounts.SaveProgress(ctx, a.ID, st); err != nil {
		return st, fmt.Errorf("saving the baseline: %w", err)
	}
	return st, nil
}

// importNew imports the mails after st.LastUID, advancing it after each.
// Imported mail is marked \Seen; unmatched and failed mail is left
// untouched.
func (r *ImapRunner) importNew(ctx context.Context, conn ImapConn, a domain.ImapAccount, st *domain.ImapAccountState) error {
	uids, err := conn.UIDsAfter(ctx, *st.LastUID)
	if err != nil {
		return err
	}
	for _, uid := range uids {
		if err := r.importOne(ctx, conn, a, *st.UIDValidity, uid); err != nil {
			return fmt.Errorf("mail %s: %w", strconv.FormatUint(uint64(uid), 10), err)
		}
		next := uid
		st.LastUID = &next
		at := r.now().UTC()
		st.LastFetchAt = &at
		if err := r.accounts.SaveProgress(ctx, a.ID, *st); err != nil {
			return fmt.Errorf("saving progress: %w", err)
		}
	}
	at := r.now().UTC()
	st.LastFetchAt = &at
	if err := r.accounts.SaveProgress(ctx, a.ID, *st); err != nil {
		return fmt.Errorf("saving progress: %w", err)
	}
	return nil
}

func (r *ImapRunner) importOne(ctx context.Context, conn ImapConn, a domain.ImapAccount, validity, uid uint32) error {
	size, err := conn.Size(ctx, uid)
	if err != nil {
		return err
	}
	var e domain.InboundEmail
	if size > r.ingest.MaxBytes() {
		e, err = r.ingest.RecordTooLarge(ctx, a, validity, uid, size)
	} else {
		var raw []byte
		if raw, err = conn.Fetch(ctx, uid); err != nil {
			return err
		}
		e, err = r.ingest.Ingest(ctx, a, validity, uid, raw)
	}
	if err != nil {
		return err
	}
	if e.Status.Imported() {
		if err := conn.MarkSeen(ctx, uid); err != nil {
			return fmt.Errorf("marking seen: %w", err)
		}
	}
	return nil
}
