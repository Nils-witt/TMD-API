package blobfs

import (
	"context"
	"fmt"
	"os"
	"path"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/usecase"
)

var _ usecase.BlobCache = (*Store)(nil)

// Has reports whether the blob with the digest is stored.
func (s *Store) Has(digest string) bool {
	if !validDigest(digest) {
		return false
	}

	_, err := s.root.Stat(blobPath(digest))

	return err == nil
}

// Fetch stores the blob with the digest as download writes it. download gets
// a file holding what an earlier, failed call left, to continue there, and
// must return an error unless the file has the content of the digest. Only
// one call per digest may run at a time.
func (s *Store) Fetch(ctx context.Context, digest string, download func(context.Context, *os.File) error) error {
	if !validDigest(digest) {
		return fmt.Errorf("%w: invalid digest %q", domain.ErrInvalid, digest)
	}

	partial := ".partial-" + digest

	f, err := s.root.OpenFile(partial, os.O_RDWR|os.O_CREATE, 0o640)
	if err != nil {
		return fmt.Errorf("blobfs: creating partial file: %w", err)
	}

	err = download(ctx, f)
	if err == nil {
		err = f.Sync()
	}

	if closeErr := f.Close(); err == nil {
		err = closeErr
	}

	if err != nil {
		return fmt.Errorf("blobfs: fetching blob %s: %w", digest, err)
	}

	name := blobPath(digest)
	if err := s.root.MkdirAll(path.Dir(name), 0o750); err != nil {
		return fmt.Errorf("blobfs: creating directory: %w", err)
	}

	if err := s.root.Rename(partial, name); err != nil {
		return fmt.Errorf("blobfs: storing blob: %w", err)
	}

	return nil
}
