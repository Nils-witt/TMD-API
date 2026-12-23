package usecase

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"slices"
	"time"

	"nilswitt.dev/tmd-api/internal/domain"
)

const (
	// blobRetry is how soon a pass that left files missing is repeated.
	blobRetry = time.Minute
	// blobRecheck is how often a complete cache is checked anyway.
	blobRecheck = time.Hour
)

// blobEntities are the entity types whose rows refer to files.
var blobEntities = []string{"log_files", "message_files", "reports"}

// BlobIndex lists the files the database refers to.
type BlobIndex interface {
	// BlobDigests returns the digests of every file, the most important
	// first.
	BlobDigests(ctx context.Context) ([]string, error)
}

// BlobCache is a BlobStore whose content is copied from other instances.
type BlobCache interface {
	Has(digest string) bool
	Fetch(ctx context.Context, digest string, download func(context.Context, *os.File) error) error
}

// BlobRemote is an instance to get files from.
type BlobRemote struct {
	Name string
	// Download writes the content of digest to dst, continuing after what
	// dst holds. An error wrapping domain.ErrNotFound means that the
	// instance does not have the file.
	Download func(ctx context.Context, digest string, dst *os.File) error
}

// BlobSyncDeps are the dependencies of a BlobSync.
type BlobSyncDeps struct {
	Index BlobIndex
	Blobs BlobCache
	// Remotes returns the instances to ask, in this order.
	Remotes func(ctx context.Context) ([]BlobRemote, error)
	Changes *ChangeFeed
	Log     *slog.Logger
}

// BlobSync gets a read-only cache the files its rows refer to. The rows
// arrive first, so a file may be missing for a while.
type BlobSync struct {
	d BlobSyncDeps
}

// NewBlobSync creates a BlobSync.
func NewBlobSync(d BlobSyncDeps) *BlobSync {
	return &BlobSync{d: d}
}

// Run keeps the files complete until ctx is done.
func (s *BlobSync) Run(ctx context.Context) {
	sub := s.d.Changes.Subscribe()
	defer sub.Close()

	for ctx.Err() == nil {
		wait := blobRecheck

		missing, err := s.Sync(ctx)
		if err != nil && ctx.Err() == nil {
			s.d.Log.WarnContext(ctx, "getting files failed", "error", err)
		}

		if err != nil || missing > 0 {
			wait = blobRetry

			s.d.Log.InfoContext(ctx, "files missing", "count", missing)
		}

		s.wait(ctx, sub, wait)
	}
}

// wait returns when rows with files changed, or after d.
func (s *BlobSync) wait(ctx context.Context, sub *ChangeSubscription, d time.Duration) {
	timer := time.NewTimer(d)
	defer timer.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			return
		case <-sub.Ready():
			types, resync := sub.Take()
			if resync || slices.ContainsFunc(types, func(t string) bool { return slices.Contains(blobEntities, t) }) {
				return
			}
		}
	}
}

// Sync gets the missing files once and returns how many are still missing.
func (s *BlobSync) Sync(ctx context.Context) (missing int, err error) {
	digests, err := s.d.Index.BlobDigests(ctx)
	if err != nil {
		return 0, err
	}

	digests = slices.DeleteFunc(digests, s.d.Blobs.Has)
	if len(digests) == 0 {
		return 0, nil
	}

	remotes, err := s.d.Remotes(ctx)
	if err != nil {
		return len(digests), err
	}

	for _, digest := range digests {
		var ok bool
		if ok, remotes = s.fetch(ctx, digest, remotes); !ok {
			missing++
		}
	}

	return missing, nil
}

// fetch gets one file from the first of remotes that has it. It returns the
// remotes without those that failed, so an unreachable one costs a pass one
// timeout rather than one per file.
func (s *BlobSync) fetch(ctx context.Context, digest string, remotes []BlobRemote) (ok bool, working []BlobRemote) {
	for i, r := range remotes {
		if ctx.Err() != nil {
			return false, nil
		}

		err := s.d.Blobs.Fetch(ctx, digest, func(ctx context.Context, dst *os.File) error { return r.Download(ctx, digest, dst) })

		switch {
		case err == nil:
			return true, append(working, remotes[i:]...)
		case errors.Is(err, domain.ErrNotFound):
			working = append(working, r)
		case ctx.Err() == nil:
			s.d.Log.WarnContext(ctx, "getting a file failed", "instance", r.Name, "digest", digest, "error", err)
		}
	}

	return false, working
}
