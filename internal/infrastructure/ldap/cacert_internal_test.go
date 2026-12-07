package ldap

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func writeTestCA(t *testing.T) string {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}

	path := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}

	return path
}

func TestNewCACertFile(t *testing.T) {
	t.Parallel()

	base := Options{URL: "ldaps://ldap.example.com", BaseDN: "dc=x"}

	t.Run("valid", func(t *testing.T) {
		t.Parallel()

		opts := base
		opts.CACertFile = writeTestCA(t)

		d, err := New(opts)
		if err != nil {
			t.Fatal(err)
		}

		if d.rootCAs == nil {
			t.Error("expected custom root CA pool")
		}
	})

	t.Run("missing file", func(t *testing.T) {
		t.Parallel()

		opts := base

		opts.CACertFile = filepath.Join(t.TempDir(), "nope.pem")
		if _, err := New(opts); err == nil {
			t.Error("expected error for missing CA file")
		}
	})

	t.Run("not PEM", func(t *testing.T) {
		t.Parallel()

		path := filepath.Join(t.TempDir(), "bad.pem")
		if err := os.WriteFile(path, []byte("not a certificate"), 0o600); err != nil {
			t.Fatal(err)
		}

		opts := base

		opts.CACertFile = path
		if _, err := New(opts); err == nil {
			t.Error("expected error for non-PEM CA file")
		}
	})

	t.Run("unset uses system roots", func(t *testing.T) {
		t.Parallel()

		d, err := New(base)
		if err != nil {
			t.Fatal(err)
		}

		if d.rootCAs != nil {
			t.Error("expected nil pool (system roots) without CA file")
		}
	})
}
