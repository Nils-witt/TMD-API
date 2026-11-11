package usecase

import (
	"context"
	"errors"
	"fmt"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// ErrBackupUnavailable is returned when go-backup-tool cannot be reached or
// answers with an error.
var ErrBackupUnavailable = errors.New("the backup server is unavailable")

// BackupStatusSource is the port of a go-backup-tool instance.
type BackupStatusSource interface {
	// Status returns every job of the instance with its targets.
	Status(ctx context.Context) ([]domain.BackupJob, error)
}

// BackupStatusService provides the state of a go-backup-tool instance's
// jobs, limited to the configured ones.
type BackupStatusService struct {
	src  BackupStatusSource
	jobs []string
}

// NewBackupStatusService returns a service providing the jobs named jobs of
// src, in that order. No names provide every job, in src's order.
func NewBackupStatusService(src BackupStatusSource, jobs []string) *BackupStatusService {
	return &BackupStatusService{src: src, jobs: jobs}
}

// Status returns the shown jobs. A configured job that src does not have is
// left out.
func (s *BackupStatusService) Status(ctx context.Context) ([]domain.BackupJob, error) {
	all, err := s.src.Status(ctx)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %w", ErrBackupUnavailable, err)
	}
	if len(s.jobs) == 0 {
		return all, nil
	}
	byName := make(map[string]domain.BackupJob, len(all))
	for _, j := range all {
		byName[j.Name] = j
	}
	out := make([]domain.BackupJob, 0, len(s.jobs))
	for _, name := range s.jobs {
		if j, ok := byName[name]; ok {
			out = append(out, j)
		}
	}
	return out, nil
}
