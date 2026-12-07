package ldap

import (
	"slices"
	"testing"

	goldap "github.com/go-ldap/ldap/v3"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

func TestToUser(t *testing.T) {
	t.Parallel()

	d, err := New(Options{URL: "ldap://localhost", BaseDN: "dc=ldap,dc=goauthentik,dc=io"})
	if err != nil {
		t.Fatal(err)
	}

	e := goldap.NewEntry("cn=alice,ou=users,dc=ldap,dc=goauthentik,dc=io", map[string][]string{
		"entryUUID":   {"0b2c-uuid"},
		"cn":          {"alice"},
		"mail":        {"alice@example.com"},
		"displayName": {"Alice A."},
		"memberOf": {
			"cn=admins,ou=groups,dc=ldap,dc=goauthentik,dc=io",
			"cn=Team\\, Ops,ou=groups,dc=ldap,dc=goauthentik,dc=io",
			"CN=Admins, OU=Groups, DC=ldap, DC=goauthentik, DC=io", // duplicate of admins
			"not a dn",
		},
	})

	u, err := d.toUser(e)
	if err != nil {
		t.Fatal(err)
	}

	if u.DirectoryID != "0b2c-uuid" || u.Username != "alice" || u.Email != "alice@example.com" || u.Name != "Alice A." {
		t.Errorf("user: %+v", u)
	}

	wantGroups := []domain.Group{
		{DN: "cn=admins,ou=groups,dc=ldap,dc=goauthentik,dc=io", Name: "admins"},
		{DN: `cn=team\, ops,ou=groups,dc=ldap,dc=goauthentik,dc=io`, Name: "Team, Ops"},
	}
	if !slices.Equal(u.Groups, wantGroups) {
		t.Errorf("groups: %+v", u.Groups)
	}

	if _, err := d.toUser(goldap.NewEntry("cn=x", map[string][]string{"cn": {"x"}})); err == nil {
		t.Error("expected error for entry without entryUUID")
	}
}

func TestNewRequiresURLAndBaseDN(t *testing.T) {
	t.Parallel()

	if _, err := New(Options{BaseDN: "dc=x"}); err == nil {
		t.Error("expected error without URL")
	}

	if _, err := New(Options{URL: "ldap://x"}); err == nil {
		t.Error("expected error without base DN")
	}
}

func TestHostOf(t *testing.T) {
	t.Parallel()

	for in, want := range map[string]string{
		"ldap://ldap.example.com:389": "ldap.example.com",
		"ldap://ldap.example.com":     "ldap.example.com",
		"ldaps://h:636/":              "h",
	} {
		if got := hostOf(in); got != want {
			t.Errorf("hostOf(%q) = %q, want %q", in, got, want)
		}
	}
}
