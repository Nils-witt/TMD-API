package middleware

import (
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// ProxyAuth reads the client certificate's common name that a reverse proxy
// forwards in a header: the CN alone, not the subject DN. The header is
// honoured only on requests whose direct peer is one of the trusted proxies,
// so a client reaching an instance directly cannot impersonate a user by
// sending the header itself.
type ProxyAuth struct {
	header  string
	trusted []netip.Prefix
}

// NewProxyAuth creates a ProxyAuth for header, trusted from the peers in
// trusted (IP addresses or CIDRs). An empty header disables proxy
// authentication.
func NewProxyAuth(header string, trusted []string) (ProxyAuth, error) {
	p := ProxyAuth{header: header}

	for _, t := range trusted {
		prefix, err := parsePrefix(t)
		if err != nil {
			return ProxyAuth{}, err
		}

		p.trusted = append(p.trusted, prefix)
	}

	return p, nil
}

// Enabled reports whether proxy authentication is configured.
func (p ProxyAuth) Enabled() bool { return p.header != "" }

// Header is the name of the header carrying the common name.
func (p ProxyAuth) Header() string { return p.header }

// CommonName returns the common name forwarded on r, and false if proxy
// authentication is disabled, the header is absent or blank, or r does not come from a
// trusted proxy. A header from an untrusted peer is ignored and logged.
func (p ProxyAuth) CommonName(r *http.Request) (string, bool) {
	if p.header == "" {
		return "", false
	}

	v := strings.TrimSpace(r.Header.Get(p.header))
	if v == "" {
		return "", false
	}

	if !p.trustedPeer(r.RemoteAddr) {
		slog.WarnContext(r.Context(), "ignoring proxy authentication header from untrusted peer",
			"header", p.header, "peer", r.RemoteAddr)

		return "", false
	}

	return v, true
}

func (p ProxyAuth) trustedPeer(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}

	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}

	addr = addr.Unmap()
	for _, prefix := range p.trusted {
		if prefix.Contains(addr) {
			return true
		}
	}

	return false
}

// parsePrefix parses an IP address or a CIDR.
func parsePrefix(s string) (netip.Prefix, error) {
	if strings.Contains(s, "/") {
		prefix, err := netip.ParsePrefix(s)
		if err != nil {
			return netip.Prefix{}, fmt.Errorf("trusted proxy %q: %w", s, err)
		}

		return prefix.Masked(), nil
	}

	addr, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Prefix{}, fmt.Errorf("trusted proxy %q: %w", s, err)
	}

	addr = addr.Unmap()

	return netip.PrefixFrom(addr, addr.BitLen()), nil
}
