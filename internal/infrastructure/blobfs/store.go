// Package blobfs implements usecase.BlobStore on the local filesystem.
//
// Each blob is stored once under <dir>/<digest[:2]>/<digest>, where digest is
// the lowercase hex SHA-256 of its content.
package blobfs

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"

	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// Store is a content-addressed blob store in a directory.
type Store struct {
	root *os.Root
}

var _ usecase.BlobStore = (*Store)(nil)

// New opens (creating it if needed) the blob directory dir.
func New(dir string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return nil, fmt.Errorf("blobfs: creating %s: %w", dir, err)
	}

	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("blobfs: opening %s: %w", dir, err)
	}

	return &Store{root: root}, nil
}

// Close releases the blob directory.
func (s *Store) Close() error {
	if err := s.root.Close(); err != nil {
		return fmt.Errorf("blobfs: closing: %w", err)
	}

	return nil
}

// Put stores the content of r and returns its digest and size. The content is
// written to a temporary file first and moved into place once complete, so a
// stored blob is never partial.
func (s *Store) Put(ctx context.Context, r io.Reader) (digest string, size int64, err error) {
	tmpName, err := tempName()
	if err != nil {
		return "", 0, err
	}

	tmp, err := s.root.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o640)
	if err != nil {
		return "", 0, fmt.Errorf("blobfs: creating temporary file: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tmp.Close()
			_ = s.root.Remove(tmpName)
		}
	}()

	h := sha256.New()

	size, err = io.Copy(io.MultiWriter(tmp, h), ctxReader{ctx: ctx, r: r})
	if err != nil {
		return "", 0, fmt.Errorf("blobfs: writing content: %w", err)
	}

	if err = tmp.Sync(); err != nil {
		return "", 0, fmt.Errorf("blobfs: syncing content: %w", err)
	}

	if err = tmp.Close(); err != nil {
		return "", 0, fmt.Errorf("blobfs: closing content: %w", err)
	}

	digest = hex.EncodeToString(h.Sum(nil))

	name := blobPath(digest)
	if err = s.root.MkdirAll(path.Dir(name), 0o750); err != nil {
		return "", 0, fmt.Errorf("blobfs: creating directory: %w", err)
	}

	if _, statErr := s.root.Stat(name); statErr == nil {
		// Already stored; identical content by construction.
		_ = s.root.Remove(tmpName)
		return digest, size, nil
	}

	if err = s.root.Rename(tmpName, name); err != nil {
		return "", 0, fmt.Errorf("blobfs: storing blob: %w", err)
	}

	return digest, size, nil
}

// Open returns the blob with the digest.
func (s *Store) Open(_ context.Context, digest string) (io.ReadSeekCloser, error) {
	if !validDigest(digest) {
		return nil, fmt.Errorf("%w: invalid digest %q", domain.ErrNotFound, digest)
	}

	f, err := s.root.Open(blobPath(digest))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: blob %s", domain.ErrNotFound, digest)
	}

	if err != nil {
		return nil, fmt.Errorf("blobfs: opening blob %s: %w", digest, err)
	}

	return f, nil
}

func blobPath(digest string) string { return digest[:2] + "/" + digest }

func validDigest(d string) bool {
	if len(d) != sha256.Size*2 {
		return false
	}

	for _, c := range d {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}

	return true
}

// tempNameBytes is the number of random bytes in a temporary upload name.
const tempNameBytes = 12

func tempName() (string, error) {
	var b [tempNameBytes]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("blobfs: generating temporary name: %w", err)
	}

	return ".upload-" + hex.EncodeToString(b[:]), nil
}

// ctxReader stops reading once ctx is done.
type ctxReader struct {
	ctx context.Context //nolint:containedctx // scoped to one io.Copy
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, fmt.Errorf("reading content: %w", err)
	}

	n, err := c.r.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		return n, fmt.Errorf("reading content: %w", err)
	}

	return n, err //nolint:wrapcheck // io.EOF must stay unwrapped
}
