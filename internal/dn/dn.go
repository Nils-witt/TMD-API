// Package dn parses LDAP / X.509 distinguished names (RFC 4514).
package dn

import (
	"errors"
	"fmt"
	"strings"

	goldap "github.com/go-ldap/ldap/v3"
)

// ErrNoCN is returned when a DN contains no CN attribute.
var ErrNoCN = errors.New("DN has no CN")

// FirstCN parses an RFC 4514 distinguished name such as
// "CN=alice,O=Example,C=DE" and returns the value of the first (most specific)
// CN attribute. The attribute type is matched case-insensitively.
func FirstCN(s string) (string, error) {
	if strings.TrimSpace(s) == "" {
		return "", errors.New("empty DN")
	}

	parsed, err := goldap.ParseDN(s)
	if err != nil {
		return "", fmt.Errorf("parsing DN: %w", err)
	}

	for _, rdn := range parsed.RDNs {
		for _, a := range rdn.Attributes {
			if strings.EqualFold(a.Type, "CN") && a.Value != "" {
				return a.Value, nil
			}
		}
	}

	return "", ErrNoCN
}

// Normalize returns the canonical form of an RFC 4514 distinguished name:
// re-encoded without insignificant whitespace and lowercased, so that DNs that
// differ only in formatting or case compare equal.
func Normalize(s string) (string, error) {
	if strings.TrimSpace(s) == "" {
		return "", errors.New("empty DN")
	}

	parsed, err := goldap.ParseDN(s)
	if err != nil {
		return "", fmt.Errorf("parsing DN: %w", err)
	}

	return strings.ToLower(parsed.String()), nil
}
