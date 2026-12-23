package usecase_test

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"slices"
	"testing"

	"nilswitt.dev/tmd-api/internal/domain"
	"nilswitt.dev/tmd-api/internal/usecase"
)

type fakeBlobs struct {
	digests []string
	stored  []string
}

func (f *fakeBlobs) BlobDigests(context.Context) ([]string, error) {
	return slices.Clone(f.digests), nil
}

func (f *fakeBlobs) Has(digest string) bool { return slices.Contains(f.stored, digest) }

func (f *fakeBlobs) Fetch(ctx context.Context, digest string, download func(context.Context, *os.File) error) error {
	if err := download(ctx, nil); err != nil {
		return err
	}

	f.stored = append(f.stored, digest)

	return nil
}

func TestBlobSync(t *testing.T) {
	t.Parallel()

	asked := map[string][]string{}
	remote := func(name string, down bool, has ...string) usecase.BlobRemote {
		return usecase.BlobRemote{Name: name, Download: func(_ context.Context, digest string, _ *os.File) error {
			asked[name] = append(asked[name], digest)

			switch {
			case down:
				return errors.New("unreachable")
			case !slices.Contains(has, digest):
				return domain.ErrNotFound
			default:
				return nil
			}
		}}
	}

	blobs := &fakeBlobs{digests: []string{"a", "b", "c", "d"}, stored: []string{"a"}}
	s := usecase.NewBlobSync(usecase.BlobSyncDeps{
		Index: blobs, Blobs: blobs, Changes: usecase.NewChangeFeed(), Log: slog.New(slog.DiscardHandler),
		Remotes: func(context.Context) ([]usecase.BlobRemote, error) {
			return []usecase.BlobRemote{remote("cloud", true), remote("elw1", false, "b"), remote("elw2", false, "b", "c")}, nil
		},
	})

	missing, err := s.Sync(t.Context())
	if err != nil || missing != 1 || !slices.Equal(blobs.stored, []string{"a", "b", "c"}) {
		t.Errorf("missing %d, stored %v (%v)", missing, blobs.stored, err)
	}

	// The unreachable cloud is asked once, the others for what they may have.
	if !slices.Equal(asked["cloud"], []string{"b"}) || !slices.Equal(asked["elw1"], []string{"b", "c", "d"}) ||
		!slices.Equal(asked["elw2"], []string{"c", "d"}) {
		t.Errorf("asked %v", asked)
	}
}
