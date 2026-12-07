// Package webhook is the outbound adapter sending the webhooks of action
// tasks (domain.WebhookTaskAction).
package webhook

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/httpx"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

var _ usecase.TaskActionExecutor = (*Client)(nil)

// maxMessageBytes bounds the answer read from a failed request.
const maxMessageBytes = 1 << 10

// maxIdleConns bounds the idle connections kept to webhook targets.
const maxIdleConns = 10

// maxDrainBytes bounds how much of a successful response body is read so the
// connection can be reused.
const maxDrainBytes = 64 << 10

// errBlockedAddress is returned when a webhook would reach an address it may
// not.
var errBlockedAddress = errors.New("address not allowed for webhooks")

// Options configures a Client.
type Options struct {
	// Timeout bounds a request, including reading the answer.
	Timeout time.Duration
	// AllowPrivate lets requests reach loopback, private, link-local and
	// other non-public addresses.
	AllowPrivate bool
	// AllowedHosts, if set, are the only hosts requests may reach: exact
	// names, or ".example.com" for its subdomains.
	AllowedHosts []string
	// UserAgent is sent with every request.
	UserAgent string
}

// Client sends webhooks.
type Client struct {
	http      *http.Client
	allowed   []string
	userAgent string
}

// New returns a Client.
func New(o Options) *Client {
	allowPrivate := o.AllowPrivate
	dialer := &net.Dialer{
		Timeout: o.Timeout,
		// The dialed address is checked, after resolving, so that a host
		// name cannot point a webhook at an internal address.
		Control: func(_, address string, _ syscall.RawConn) error {
			if allowPrivate {
				return nil
			}

			return checkAddress(address)
		},
	}
	transport := &http.Transport{
		// No proxy: it would dial the proxy, not the checked target.
		Proxy:                 nil,
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          maxIdleConns,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   o.Timeout,
		ResponseHeaderTimeout: o.Timeout,
	}

	allowed := make([]string, 0, len(o.AllowedHosts))
	for _, h := range o.AllowedHosts {
		if h = strings.ToLower(strings.TrimSpace(h)); h != "" {
			allowed = append(allowed, h)
		}
	}

	return &Client{
		http: &http.Client{
			Transport: transport,
			Timeout:   o.Timeout,
			// A redirect could lead anywhere; the answer counts as it is.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		allowed:   allowed,
		userAgent: o.UserAgent,
	}
}

// checkAddress refuses host:port addresses that are not public unicast.
func checkAddress(address string) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("%w: %s", errBlockedAddress, address)
	}

	ip, err := netip.ParseAddr(host)
	if err != nil {
		return fmt.Errorf("%w: %s", errBlockedAddress, address)
	}

	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() ||
		cgnat.Contains(ip) {
		return fmt.Errorf("%w: %s is not public", errBlockedAddress, ip)
	}

	return nil
}

// cgnat is the shared address space (RFC 6598), not public either.
var cgnat = netip.MustParsePrefix("100.64.0.0/10")

// hostAllowed reports whether the URL's host is one of the allowed ones (all
// are without a list).
func (c *Client) hostAllowed(u *url.URL) bool {
	if len(c.allowed) == 0 {
		return true
	}

	host := strings.ToLower(u.Hostname())
	for _, a := range c.allowed {
		if host == a || (strings.HasPrefix(a, ".") && strings.HasSuffix(host, a)) {
			return true
		}
	}

	return false
}

// Execute implements usecase.TaskActionExecutor for webhooks: a 2xx answer
// is success.
func (c *Client) Execute(ctx context.Context, req usecase.TaskActionRequest) (domain.TaskActionResult, error) {
	hook, ok := req.Action.(*domain.WebhookTaskAction)
	if !ok {
		return domain.TaskActionResult{}, fmt.Errorf("not a webhook: %s", req.Action.Kind())
	}

	wr, err := hook.Request(req.Task, req.Mission, req.Actor, req.At)
	if err != nil {
		return domain.TaskActionResult{}, err
	}

	u, err := url.Parse(wr.URL)
	if err != nil {
		return domain.TaskActionResult{}, fmt.Errorf("webhook URL: %w", err)
	}

	if !c.hostAllowed(u) {
		return domain.TaskActionResult{}, fmt.Errorf("%w: host %s is not allowed", errBlockedAddress, u.Hostname())
	}

	var body io.Reader
	if wr.Body != nil {
		body = bytes.NewReader(wr.Body)
	}

	httpReq, err := http.NewRequestWithContext(ctx, wr.Method, u.String(), body)
	if err != nil {
		return domain.TaskActionResult{}, fmt.Errorf("building webhook request: %w", err)
	}

	if c.userAgent != "" {
		httpReq.Header.Set("User-Agent", c.userAgent)
	}

	for _, h := range wr.Headers {
		httpReq.Header.Set(h.Name, h.Value)
	}

	resp, err := c.http.Do(httpReq)
	if err != nil {
		return domain.TaskActionResult{}, fmt.Errorf("sending webhook: %w", redact(err))
	}

	defer func() { _ = resp.Body.Close() }()

	if httpx.IsSuccess(resp.StatusCode) {
		httpx.Drain(resp.Body, maxDrainBytes)
		return domain.TaskActionResult{HTTPStatus: resp.StatusCode}, nil
	}

	msg, _ := io.ReadAll(io.LimitReader(resp.Body, maxMessageBytes))
	text := strings.TrimSpace(strings.ToValidUTF8(string(msg), "�"))

	err = fmt.Errorf("webhook answered %s", resp.Status)
	if text != "" && utf8.ValidString(text) {
		err = fmt.Errorf("webhook answered %s: %s", resp.Status, text)
	}

	return domain.TaskActionResult{HTTPStatus: resp.StatusCode}, &domain.TaskActionError{HTTPStatus: resp.StatusCode, Err: err}
}

// redact drops the URL from a client error: its query may hold a secret.
func redact(err error) error {
	if ue, ok := errors.AsType[*url.Error](err); ok {
		return ue.Err
	}

	return err
}
