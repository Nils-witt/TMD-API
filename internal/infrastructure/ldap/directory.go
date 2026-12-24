// Package ldap implements usecase.UserDirectory against an LDAP server
// (e.g. the Authentik LDAP outpost).
package ldap

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"time"

	goldap "github.com/go-ldap/ldap/v3"

	"nilswitt.dev/tmd-api/internal/dn"
	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/usecase"
)

// Options configures a Directory.
type Options struct {
	URL      string
	StartTLS bool
	// InsecureSkipVerify accepts any server certificate. Insecure: only for
	// self-signed or otherwise untrusted test directories.
	InsecureSkipVerify bool
	// CACertFile is a PEM file with CA certificates trusted in addition to the
	// system roots when verifying the server certificate.
	CACertFile   string
	BindDN       string
	BindPassword string
	BaseDN       string
	// UserFilter restricts searches to user entries, e.g. "(objectClass=user)".
	UserFilter    string
	IDAttr        string
	UsernameAttr  string
	EmailAttr     string
	NameAttr      string
	GroupsAttr    string
	Timeout       time.Duration
	TLSServerName string
}

// Directory implements usecase.UserDirectory. It opens a new connection per
// lookup, which keeps it simple and robust for the low call volume (first
// logins and the periodic sync).
type Directory struct {
	opts    Options
	rootCAs *x509.CertPool // nil = system roots
}

var _ usecase.UserDirectory = (*Directory)(nil)

// New creates a Directory. Empty attribute names fall back to the defaults of
// the Authentik LDAP outpost.
func New(opts Options) (*Directory, error) {
	if opts.URL == "" || opts.BaseDN == "" {
		return nil, errors.New("ldap: url and base DN must not be empty")
	}

	def := func(s *string, v string) {
		if *s == "" {
			*s = v
		}
	}
	def(&opts.UserFilter, "(objectClass=user)")
	def(&opts.IDAttr, "entryUUID")
	def(&opts.UsernameAttr, "cn")
	def(&opts.EmailAttr, "mail")
	def(&opts.NameAttr, "displayName")
	def(&opts.GroupsAttr, "memberOf")

	if opts.Timeout == 0 {
		opts.Timeout = 10 * time.Second
	}

	dir := &Directory{opts: opts}
	if opts.CACertFile != "" {
		pool, err := loadCertPool(opts.CACertFile)
		if err != nil {
			return nil, err
		}

		dir.rootCAs = pool
	}

	return dir, nil
}

// loadCertPool returns the system roots plus the PEM certificates in path.
func loadCertPool(path string) (*x509.CertPool, error) {
	pem, err := os.ReadFile(path) //nolint:gosec // path comes from trusted configuration
	if err != nil {
		return nil, fmt.Errorf("ldap: reading CA cert file: %w", err)
	}

	pool, err := x509.SystemCertPool()
	if err != nil {
		pool = x509.NewCertPool()
	}

	if !pool.AppendCertsFromPEM(pem) {
		return nil, fmt.Errorf("ldap: no PEM certificates found in %s", path)
	}

	return pool, nil
}

// FindByUsername returns the directory user with the given username.
func (d *Directory) FindByUsername(ctx context.Context, username string) (domain.User, error) {
	return d.findOne(ctx, d.opts.UsernameAttr, username)
}

// FindByEmail returns the directory user with the given email address.
func (d *Directory) FindByEmail(ctx context.Context, email string) (domain.User, error) {
	return d.findOne(ctx, d.opts.EmailAttr, email)
}

// FindByID returns the directory user with the given directory ID.
func (d *Directory) FindByID(ctx context.Context, id string) (domain.User, error) {
	return d.findOne(ctx, d.opts.IDAttr, id)
}

func (d *Directory) findOne(ctx context.Context, attr, value string) (domain.User, error) {
	// go-ldap has no context support; honour cancellation before dialing.
	if err := ctx.Err(); err != nil {
		return domain.User{}, fmt.Errorf("ldap: %w", err)
	}

	conn, err := d.connect()
	if err != nil {
		return domain.User{}, err
	}

	defer func() { _ = conn.Close() }()

	filter := fmt.Sprintf("(&%s(%s=%s))", d.opts.UserFilter, attr, goldap.EscapeFilter(value))
	req := goldap.NewSearchRequest(
		d.opts.BaseDN, goldap.ScopeWholeSubtree, goldap.NeverDerefAliases,
		2, int(d.opts.Timeout.Seconds()), false, filter,
		[]string{d.opts.IDAttr, d.opts.UsernameAttr, d.opts.EmailAttr, d.opts.NameAttr, d.opts.GroupsAttr},
		nil,
	)

	res, err := conn.Search(req)
	if err != nil && !goldap.IsErrorWithCode(err, goldap.LDAPResultSizeLimitExceeded) {
		return domain.User{}, fmt.Errorf("ldap: search %s: %w", filter, err)
	}

	if res == nil || len(res.Entries) == 0 {
		return domain.User{}, fmt.Errorf("%w: %s=%q", domain.ErrUserNotFound, attr, value)
	}

	if len(res.Entries) > 1 {
		return domain.User{}, fmt.Errorf("ldap: %w: %s=%q", domain.ErrUserAmbiguous, attr, value)
	}

	return d.toUser(res.Entries[0])
}

func (d *Directory) connect() (*goldap.Conn, error) {
	tlsCfg := &tls.Config{
		MinVersion:         tls.VersionTLS12,
		ServerName:         d.opts.TLSServerName,
		RootCAs:            d.rootCAs,
		InsecureSkipVerify: d.opts.InsecureSkipVerify, //nolint:gosec // opt-in via LDAP_TLS_INSECURE_SKIP_VERIFY
	}

	conn, err := goldap.DialURL(d.opts.URL,
		goldap.DialWithTLSConfig(tlsCfg),
		goldap.DialWithDialer(&net.Dialer{Timeout: d.opts.Timeout}),
	)
	if err != nil {
		return nil, fmt.Errorf("ldap: dialing %s: %w", d.opts.URL, err)
	}

	conn.SetTimeout(d.opts.Timeout)

	if d.opts.StartTLS {
		if tlsCfg.ServerName == "" {
			tlsCfg.ServerName = hostOf(d.opts.URL)
		}

		if err := conn.StartTLS(tlsCfg); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("ldap: starttls: %w", err)
		}
	}

	if d.opts.BindDN != "" {
		if err := conn.Bind(d.opts.BindDN, d.opts.BindPassword); err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("ldap: bind as %q: %w", d.opts.BindDN, err)
		}
	}

	return conn, nil
}

func (d *Directory) toUser(e *goldap.Entry) (domain.User, error) {
	u := domain.User{
		DirectoryID: e.GetAttributeValue(d.opts.IDAttr),
		Username:    e.GetAttributeValue(d.opts.UsernameAttr),
		Email:       e.GetAttributeValue(d.opts.EmailAttr),
		Name:        e.GetAttributeValue(d.opts.NameAttr),
		Groups:      []domain.Group{},
	}
	if u.DirectoryID == "" || u.Username == "" {
		return domain.User{}, fmt.Errorf("ldap: entry %q lacks %s or %s", e.DN, d.opts.IDAttr, d.opts.UsernameAttr)
	}

	seen := map[string]bool{}

	for _, g := range e.GetAttributeValues(d.opts.GroupsAttr) {
		group, ok := toGroup(g)
		if !ok || seen[group.DN] {
			continue
		}

		seen[group.DN] = true
		u.Groups = append(u.Groups, group)
	}

	return u, nil
}

// toGroup turns a group DN (a memberOf value) into a Group keyed by its
// canonical DN and named by its CN. Values that are not a DN with a CN are
// rejected.
func toGroup(groupDN string) (domain.Group, bool) {
	name, err := dn.FirstCN(groupDN)
	if err != nil {
		return domain.Group{}, false
	}

	canonical, err := dn.Normalize(groupDN)
	if err != nil {
		return domain.Group{}, false
	}

	return domain.Group{DN: canonical, Name: name}, true
}

func hostOf(rawURL string) string {
	_, rest, _ := strings.Cut(rawURL, "://")

	host, _, _ := strings.Cut(rest, "/")
	if h, _, ok := strings.Cut(host, ":"); ok {
		return h
	}

	return host
}
