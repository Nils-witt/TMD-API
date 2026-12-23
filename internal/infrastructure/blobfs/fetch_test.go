package blobfs_test

import (
	"context"
	"errors"
	"io"
	"os"
	"testing"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/infrastructure/blobfs"
)

func TestFetch(t *testing.T) {
	t.Parallel()

	const digest = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" // abc

	store, err := blobfs.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	t.Cleanup(func() { _ = store.Close() })

	cut := errors.New("connection lost")

	err = store.Fetch(t.Context(), digest, func(_ context.Context, f *os.File) error {
		_, _ = f.WriteString("ab")
		return cut
	})
	if !errors.Is(err, cut) || store.Has(digest) {
		t.Fatalf("an interrupted download: %v, stored %t", err, store.Has(digest))
	}

	err = store.Fetch(t.Context(), digest, func(_ context.Context, f *os.File) error {
		if b, _ := io.ReadAll(f); string(b) != "ab" {
			t.Errorf("continues after %q", b)
		}

		_, err := f.WriteString("c")

		return err
	})
	if err != nil || !store.Has(digest) {
		t.Fatalf("the resumed download: %v, stored %t", err, store.Has(digest))
	}

	r, err := store.Open(t.Context(), digest)
	if err != nil {
		t.Fatal(err)
	}

	if b, _ := io.ReadAll(r); string(b) != "abc" {
		t.Errorf("stored %q", b)
	}

	_ = r.Close()

	err = store.Fetch(t.Context(), "../x", func(context.Context, *os.File) error { return nil })
	if !errors.Is(err, domain.ErrInvalid) {
		t.Errorf("a path as digest: %v", err)
	}
}
