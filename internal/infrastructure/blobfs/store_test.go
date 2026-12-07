package blobfs_test

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/blobfs"
)

func TestBlobStore(t *testing.T) {
	t.Parallel()

	store, err := blobfs.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	ctx := t.Context()

	d1, n1, err := store.Put(ctx, bytes.NewReader([]byte("abc")))
	if err != nil {
		t.Fatal(err)
	}

	d2, _, err := store.Put(ctx, bytes.NewReader([]byte("abc")))
	if err != nil || d1 != d2 || n1 != 3 || d1 != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatalf("put: %q %d / %q %v", d1, n1, d2, err)
	}

	r, err := store.Open(ctx, d1)
	if err != nil {
		t.Fatal(err)
	}

	if b, _ := io.ReadAll(r); string(b) != "abc" {
		t.Errorf("content %q", b)
	}

	_ = r.Close()

	if _, err := store.Open(ctx, strings.Repeat("0", 64)); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("missing blob: %v", err)
	}

	if _, err := store.Open(ctx, "../etc/passwd"); !errors.Is(err, domain.ErrNotFound) {
		t.Errorf("invalid digest: %v", err)
	}
}
