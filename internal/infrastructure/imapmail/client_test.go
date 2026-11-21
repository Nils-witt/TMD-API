package imapmail

import (
	"bytes"
	"context"
	"net"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// greenMailImage is the IMAP server of the integration test, as in
// compose.yaml's mail service.
const greenMailImage = "greenmail/standalone:2.1.3"

// greenMailOpts serve IMAP on 3143 with the user leitstelle@example.org.
const greenMailOpts = "-Dgreenmail.setup.test.all -Dgreenmail.hostname=0.0.0.0 " +
	"-Dgreenmail.users=leitstelle:secret@example.org -Dgreenmail.users.login=email"

// startGreenMail starts a GreenMail server and
// returns its IMAP address. The test is skipped with -short and without
// Docker.
func startGreenMail(t *testing.T) (host string, port int) {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping IMAP container test in -short mode")
	}
	ctx := t.Context()
	var ctr testcontainers.Container
	var runErr error
	func() {
		defer func() {
			if r := recover(); r != nil {
				t.Skipf("docker not available: %v", r)
			}
		}()
		ctr, runErr = testcontainers.Run(ctx, greenMailImage,
			testcontainers.WithExposedPorts("3143/tcp"),
			testcontainers.WithEnv(map[string]string{"GREENMAIL_OPTS": greenMailOpts}),
			// The port opens before the users exist; the API server starts last.
			testcontainers.WithWaitStrategy(wait.ForAll(
				wait.ForListeningPort("3143/tcp"), wait.ForLog("Starting GreenMail API server"),
			).WithDeadline(2*time.Minute)),
		)
	}()
	if runErr != nil {
		if ctr == nil {
			t.Skipf("docker not available: %v", runErr)
		}
		t.Fatal(runErr)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = testcontainers.TerminateContainer(ctr, testcontainers.StopContext(ctx))
	})
	h, err := ctr.Host(ctx)
	if err != nil {
		t.Fatal(err)
	}
	p, err := ctr.MappedPort(ctx, "3143/tcp")
	if err != nil {
		t.Fatal(err)
	}
	return h, int(p.Num())
}

// deliver appends raw to the user's INBOX, as a mail arriving.
func deliver(t *testing.T, host string, port int, user string, raw []byte) {
	t.Helper()
	c, err := imapclient.DialInsecure(net.JoinHostPort(host, strconv.Itoa(port)), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if err := c.Login(user, "secret").Wait(); err != nil {
		t.Fatal(err)
	}
	cmd := c.Append("INBOX", int64(len(raw)), nil)
	if _, err := cmd.Write(raw); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
}

func TestDialerAgainstGreenMail(t *testing.T) {
	t.Parallel()
	host, port := startGreenMail(t)
	const user = "leitstelle@example.org"
	cfg := usecase.ImapConfig{Host: host, Port: port, TLSMode: domain.ImapNoTLS, Username: user, Password: "secret"}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()

	// Log in before the first mail arrives.
	conn, err := New().Dial(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	before := time.Now().Add(-time.Second)
	first := []byte("From: a@example.org\r\nTo: elw1@example.org\r\nSubject: one\r\n\r\nHallo\r\n")
	deliver(t, host, port, user, first)

	mbox, err := conn.Select(ctx, "INBOX")
	if err != nil {
		t.Fatal(err)
	}
	if mbox.Messages != 1 || mbox.UIDValidity == 0 {
		t.Fatalf("mailbox %+v", mbox)
	}
	uids, err := conn.UIDsAfter(ctx, 0)
	if err != nil || len(uids) != 1 {
		t.Fatalf("UIDsAfter = %v, %v", uids, err)
	}
	uid := uids[0]
	if after, err := conn.UIDsAfter(ctx, uid); err != nil || len(after) != 0 {
		t.Fatalf("UIDsAfter(last) = %v, %v", after, err)
	}
	if got, ok, err := conn.FirstUIDSince(ctx, before); err != nil || !ok || got != uid {
		t.Fatalf("FirstUIDSince(before) = %d %v %v", got, ok, err)
	}
	if _, ok, err := conn.FirstUIDSince(ctx, time.Now().Add(time.Hour)); err != nil || ok {
		t.Fatalf("FirstUIDSince(future) = %v %v", ok, err)
	}
	size, err := conn.Size(ctx, uid)
	// GreenMail reports the body's size only; the import checks the fetched
	// mail's length again.
	if err != nil || size <= 0 || size > int64(len(first)) {
		t.Fatalf("Size = %d, %v", size, err)
	}
	raw, err := conn.Fetch(ctx, uid)
	if err != nil || !bytes.Equal(raw, first) {
		t.Fatalf("Fetch = %q, %v", raw, err)
	}
	if err := conn.MarkSeen(ctx, uid); err != nil {
		t.Fatal(err)
	}
	if !seen(t, host, port, user, uid) {
		t.Error("not marked seen")
	}

	// IDLE wakes up when a mail arrives.
	if !conn.CanIdle() {
		t.Fatal("GreenMail supports IDLE")
	}
	woke := make(chan error, 1)
	start := time.Now()
	go func() { woke <- conn.Wait(ctx, 30*time.Second) }()
	time.Sleep(500 * time.Millisecond)
	deliver(t, host, port, user, []byte("From: a@example.org\r\nTo: x@example.org\r\nSubject: two\r\n\r\nx\r\n"))
	if err := <-woke; err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 20*time.Second {
		t.Error("IDLE did not wake up on new mail")
	}
	if uids, err := conn.UIDsAfter(ctx, uid); err != nil || len(uids) != 1 {
		t.Fatalf("new mail = %v, %v", uids, err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}

	cfg.Password = ""
	cfg.Port = 1
	if _, err := New().Dial(ctx, cfg); err == nil {
		t.Error("dialled a closed port")
	}
}

func seen(t *testing.T, host string, port int, user string, uid uint32) bool {
	t.Helper()
	c, err := imapclient.DialInsecure(net.JoinHostPort(host, strconv.Itoa(port)), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if err := c.Login(user, "secret").Wait(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Select("INBOX", &imap.SelectOptions{ReadOnly: true}).Wait(); err != nil {
		t.Fatal(err)
	}
	msgs, err := c.Fetch(imap.UIDSetNum(imap.UID(uid)), &imap.FetchOptions{Flags: true, UID: true}).Collect()
	if err != nil || len(msgs) != 1 {
		t.Fatalf("fetching flags: %v", err)
	}
	return slices.Contains(msgs[0].Flags, imap.FlagSeen)
}
