package dn_test

import (
	"testing"

	"github.com/nils-witt/universal-go-api/internal/dn"
)

func TestFirstCN(t *testing.T) {
	t.Parallel()

	tests := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{in: "CN=alice,O=Example,C=DE", want: "alice"},
		{in: "cn=bob,ou=people,dc=example,dc=org", want: "bob"},
		{in: `CN=Doe\, John,O=Example`, want: "Doe, John"},
		{in: "CN=first,CN=second,O=Example", want: "first"},
		{in: "OU=Users+CN=multi,O=Example", want: "multi"},
		{in: "O=Example,CN=late", want: "late"},
		{in: "O=Example,C=DE", wantErr: true},
		{in: "", wantErr: true},
		{in: "   ", wantErr: true},
		{in: "not a dn", wantErr: true},
		{in: "CN=", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.in, func(t *testing.T) {
			t.Parallel()

			got, err := dn.FirstCN(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %q", got)
				}

				return
			}

			if err != nil || got != tc.want {
				t.Fatalf("FirstCN(%q) = %q, %v; want %q", tc.in, got, err, tc.want)
			}
		})
	}
}

func TestNormalize(t *testing.T) {
	t.Parallel()

	tests := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{in: "cn=admins,ou=groups,dc=example,dc=org", want: "cn=admins,ou=groups,dc=example,dc=org"},
		{in: "CN=Admins, OU=Groups, DC=Example, DC=org", want: "cn=admins,ou=groups,dc=example,dc=org"},
		{in: `CN=Team\, Ops,O=Example`, want: `cn=team\, ops,o=example`},
		{in: "", wantErr: true},
		{in: "not a dn", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.in, func(t *testing.T) {
			t.Parallel()

			got, err := dn.Normalize(tc.in)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("expected error, got %q", got)
				}

				return
			}

			if err != nil || got != tc.want {
				t.Fatalf("Normalize(%q) = %q, %v; want %q", tc.in, got, err, tc.want)
			}
		})
	}
}
