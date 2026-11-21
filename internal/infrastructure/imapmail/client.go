// Package imapmail connects to IMAP servers with go-imap v2 for the mail
// import: log in, select a folder, find and fetch new mail, mark it seen
// and wait for more with IDLE.
package imapmail

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/emersion/go-sasl"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// dialTimeout bounds establishing the TCP connection.
const dialTimeout = 15 * time.Second

// Dialer implements usecase.ImapDialer.
type Dialer struct{}

var _ usecase.ImapDialer = Dialer{}

// New returns a Dialer.
func New() Dialer { return Dialer{} }

// conn implements usecase.ImapConn.
type conn struct {
	c *imapclient.Client
	// newMail is signalled when the server announces a changed message
	// count of the selected folder.
	newMail chan struct{}
	// stop ends watching the dial context.
	stop func() bool

	mu     sync.Mutex
	closed bool
}

// Dial connects to cfg's server as its TLS mode says and logs in with
// SASL PLAIN, or LOGIN when the server does not offer PLAIN. The connection
// is closed when ctx is done.
func (Dialer) Dial(ctx context.Context, cfg usecase.ImapConfig) (usecase.ImapConn, error) {
	cn := &conn{newMail: make(chan struct{}, 1)}
	opts := &imapclient.Options{
		TLSConfig: &tls.Config{
			ServerName:         cfg.Host,
			InsecureSkipVerify: cfg.SkipVerify, //nolint:gosec // an account manager's explicit choice per account
			MinVersion:         tls.VersionTLS12,
		},
		Dialer: &net.Dialer{Timeout: dialTimeout},
		UnilateralDataHandler: &imapclient.UnilateralDataHandler{
			Mailbox: func(data *imapclient.UnilateralDataMailbox) {
				if data.NumMessages != nil {
					cn.signal()
				}
			},
			Expunge: func(uint32) {},
		},
	}
	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port))
	type result struct {
		c   *imapclient.Client
		err error
	}
	done := make(chan result, 1)
	go func() {
		var r result
		switch cfg.TLSMode {
		case domain.ImapTLS:
			r.c, r.err = imapclient.DialTLS(addr, opts)
		case domain.ImapStartTLS:
			r.c, r.err = imapclient.DialStartTLS(addr, opts)
		case domain.ImapNoTLS:
			r.c, r.err = imapclient.DialInsecure(addr, opts)
		default:
			r.err = fmt.Errorf("unknown TLS mode %q", cfg.TLSMode)
		}
		done <- r
	}()
	var r result
	select {
	case r = <-done:
	case <-ctx.Done():
		go func() {
			if r := <-done; r.c != nil {
				_ = r.c.Close()
			}
		}()
		return nil, fmt.Errorf("connecting: %w", ctx.Err())
	}
	if r.err != nil {
		return nil, fmt.Errorf("connecting to %s: %w", addr, r.err)
	}
	cn.c = r.c
	cn.stop = context.AfterFunc(ctx, func() { _ = cn.Close() })
	if err := cn.login(cfg); err != nil {
		_ = cn.Close()
		return nil, err
	}
	return cn, nil
}

func (cn *conn) login(cfg usecase.ImapConfig) error {
	if err := cn.c.WaitGreeting(); err != nil {
		return fmt.Errorf("reading the greeting: %w", err)
	}
	var err error
	if slices.Contains(cn.c.Caps().AuthMechanisms(), sasl.Plain) {
		err = cn.c.Authenticate(sasl.NewPlainClient("", cfg.Username, cfg.Password))
	} else {
		err = cn.c.Login(cfg.Username, cfg.Password).Wait()
	}
	if err != nil {
		return fmt.Errorf("logging in: %w", err)
	}
	return nil
}

func (cn *conn) signal() {
	select {
	case cn.newMail <- struct{}{}:
	default:
	}
}

// ctxErr prefers ctx's error over err, as a cancelled ctx closes the
// connection and makes the command fail.
func ctxErr(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return fmt.Errorf("imap: %w", ctx.Err())
	}
	return err
}

func (cn *conn) Select(ctx context.Context, folder string) (usecase.ImapMailbox, error) {
	data, err := cn.c.Select(folder, nil).Wait()
	if err != nil {
		return usecase.ImapMailbox{}, ctxErr(ctx, fmt.Errorf("selecting %q: %w", folder, err))
	}
	if data.ReadOnly {
		return usecase.ImapMailbox{}, fmt.Errorf("folder %q is read-only", folder)
	}
	return usecase.ImapMailbox{UIDValidity: data.UIDValidity, UIDNext: uint32(data.UIDNext), Messages: data.NumMessages}, nil
}

func (cn *conn) FirstUIDSince(ctx context.Context, since time.Time) (uint32, bool, error) {
	// SINCE compares dates only, so search from the day before (time zones)
	// and compare the arrival times.
	data, err := cn.c.UIDSearch(&imap.SearchCriteria{Since: since.AddDate(0, 0, -1)}, nil).Wait()
	if err != nil {
		return 0, false, ctxErr(ctx, fmt.Errorf("searching: %w", err))
	}
	uids := data.AllUIDs()
	if len(uids) == 0 {
		return 0, false, nil
	}
	msgs, err := cn.c.Fetch(imap.UIDSetNum(uids...), &imap.FetchOptions{UID: true, InternalDate: true}).Collect()
	if err != nil {
		return 0, false, ctxErr(ctx, fmt.Errorf("fetching arrival times: %w", err))
	}
	var first uint32
	found := false
	for _, m := range msgs {
		if !m.InternalDate.Before(since) && (!found || uint32(m.UID) < first) {
			first, found = uint32(m.UID), true
		}
	}
	return first, found, nil
}

func (cn *conn) UIDsAfter(ctx context.Context, uid uint32) ([]uint32, error) {
	set := imap.UIDSet{imap.UIDRange{Start: imap.UID(uid + 1), Stop: 0}}
	data, err := cn.c.UIDSearch(&imap.SearchCriteria{UID: []imap.UIDSet{set}}, nil).Wait()
	if err != nil {
		return nil, ctxErr(ctx, fmt.Errorf("searching new mail: %w", err))
	}
	// "n:*" includes the last message even when its UID is below n.
	var out []uint32
	for _, u := range data.AllUIDs() {
		if uint32(u) > uid {
			out = append(out, uint32(u))
		}
	}
	slices.Sort(out)
	return out, nil
}

func (cn *conn) fetchOne(ctx context.Context, uid uint32, opts *imap.FetchOptions) (*imapclient.FetchMessageBuffer, error) {
	opts.UID = true
	msgs, err := cn.c.Fetch(imap.UIDSetNum(imap.UID(uid)), opts).Collect()
	if err != nil {
		return nil, ctxErr(ctx, err)
	}
	for _, m := range msgs {
		if uint32(m.UID) == uid {
			return m, nil
		}
	}
	return nil, fmt.Errorf("mail %d is gone", uid)
}

func (cn *conn) Size(ctx context.Context, uid uint32) (int64, error) {
	m, err := cn.fetchOne(ctx, uid, &imap.FetchOptions{RFC822Size: true})
	if err != nil {
		return 0, fmt.Errorf("fetching the size: %w", err)
	}
	return m.RFC822Size, nil
}

func (cn *conn) Fetch(ctx context.Context, uid uint32) ([]byte, error) {
	section := &imap.FetchItemBodySection{Peek: true}
	m, err := cn.fetchOne(ctx, uid, &imap.FetchOptions{BodySection: []*imap.FetchItemBodySection{section}})
	if err != nil {
		return nil, fmt.Errorf("fetching the mail: %w", err)
	}
	raw := m.FindBodySection(section)
	if raw == nil {
		return nil, errors.New("fetching the mail: the server sent no body")
	}
	return raw, nil
}

func (cn *conn) MarkSeen(ctx context.Context, uid uint32) error {
	err := cn.c.Store(imap.UIDSetNum(imap.UID(uid)), &imap.StoreFlags{
		Op: imap.StoreFlagsAdd, Silent: true, Flags: []imap.Flag{imap.FlagSeen},
	}, nil).Close()
	return ctxErr(ctx, err)
}

func (cn *conn) CanIdle() bool {
	caps := cn.c.Caps()
	return caps.Has(imap.CapIdle) || caps.Has(imap.CapIMAP4rev2)
}

func (cn *conn) Wait(ctx context.Context, maxWait time.Duration) error {
	timer := time.NewTimer(maxWait)
	defer timer.Stop()
	if !cn.CanIdle() {
		select {
		case <-ctx.Done():
			return ctxErr(ctx, nil)
		case <-cn.c.Closed():
			return errors.New("the server closed the connection")
		case <-timer.C:
			// Keeps the connection alive and lets the server report changes.
			return ctxErr(ctx, cn.c.Noop().Wait())
		}
	}
	idle, err := cn.c.Idle()
	if err != nil {
		return ctxErr(ctx, fmt.Errorf("starting IDLE: %w", err))
	}
	var waitErr error
	select {
	case <-ctx.Done():
		waitErr = ctxErr(ctx, nil)
	case <-cn.c.Closed():
		waitErr = errors.New("the server closed the connection")
	case <-cn.newMail:
	case <-timer.C:
	}
	if waitErr != nil {
		return waitErr
	}
	if err := idle.Close(); err != nil {
		return ctxErr(ctx, fmt.Errorf("ending IDLE: %w", err))
	}
	return ctxErr(ctx, idle.Wait())
}

func (cn *conn) Close() error {
	cn.mu.Lock()
	defer cn.mu.Unlock()
	if cn.closed {
		return nil
	}
	cn.closed = true
	if cn.stop != nil {
		cn.stop()
	}
	if cn.c == nil {
		return nil
	}
	// No LOGOUT: it could block on an unresponsive server, and closing
	// ends the session as well.
	if err := cn.c.Close(); err != nil {
		return fmt.Errorf("closing the IMAP connection: %w", err)
	}
	return nil
}
