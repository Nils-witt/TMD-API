package usecase

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// ErrBackupUnavailable is returned when go-backup-tool cannot be reached or
// answers with an error.
var ErrBackupUnavailable = errors.New("the backup server is unavailable")

const (
	// maxBackupURL bounds an instance URL.
	maxBackupURL = 2048
	// maxBackupToken bounds an API token.
	maxBackupToken = 4096
	// maxBackupJobs bounds the shown job names of an instance.
	maxBackupJobs = 100
)

// BackupStatusSource is the port of a go-backup-tool instance.
type BackupStatusSource interface {
	// Status returns every job of the instance with its targets.
	Status(ctx context.Context) ([]domain.BackupJob, error)
}

// BackupClientFactory returns the source of the instance at url,
// authenticating with token.
type BackupClientFactory func(url, token string) (BackupStatusSource, error)

// BackupInstanceStatus is an instance with its shown jobs, or Err (wrapping
// ErrBackupUnavailable) when it could not be read.
type BackupInstanceStatus struct {
	Instance domain.BackupInstance
	Jobs     []domain.BackupJob
	Err      error
	// Version is the instance's release (or short commit); empty when its
	// source reports none (VersionReporter) or it could not be read.
	Version string
}

// BackupStatusService provides the state of the configured go-backup-tool
// instances' jobs.
type BackupStatusService struct {
	repo      BackupInstanceRepository
	newClient BackupClientFactory

	mu sync.Mutex
	// clients keeps a source per URL and token, so their connections are
	// reused between requests.
	clients map[string]BackupStatusSource
}

// NewBackupStatusService returns a service reading the instances of repo
// through the sources newClient returns.
func NewBackupStatusService(repo BackupInstanceRepository, newClient BackupClientFactory) *BackupStatusService {
	return &BackupStatusService{repo: repo, newClient: newClient, clients: map[string]BackupStatusSource{}}
}

// Status reads every instance at once, in name order. An instance that
// cannot be read has Err set and does not fail the others.
func (s *BackupStatusService) Status(ctx context.Context) ([]BackupInstanceStatus, error) {
	instances, err := s.repo.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing backup instances: %w", err)
	}

	tokens, err := s.repo.Tokens(ctx)
	if err != nil {
		return nil, err
	}

	sources := s.sources(instances, tokens)
	out := make([]BackupInstanceStatus, len(instances))

	var wg sync.WaitGroup

	for i, inst := range instances {
		out[i].Instance = inst

		src := sources[i]
		if src == nil {
			out[i].Err = fmt.Errorf("%w: instance %q has no usable URL and token", ErrBackupUnavailable, inst.Name)
			continue
		}

		wg.Go(func() {
			jobs, err := src.Status(ctx)
			if err != nil {
				out[i].Err = fmt.Errorf("%w: %w", ErrBackupUnavailable, err)
				return
			}

			out[i].Jobs = shownJobs(jobs, inst.Jobs)

			if r, ok := src.(VersionReporter); ok {
				// An unknown version leaves it empty; the status still shows.
				if v, err := r.Version(ctx); err == nil {
					out[i].Version = v
				}
			}
		})
	}

	wg.Wait()

	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("reading backup status: %w", err)
	}

	return out, nil
}

// sources returns the source of each instance (nil if it has none), keeping
// only the current ones cached.
func (s *BackupStatusService) sources(instances []domain.BackupInstance, tokens map[string]string) []BackupStatusSource {
	s.mu.Lock()
	defer s.mu.Unlock()

	kept := make(map[string]BackupStatusSource, len(instances))

	out := make([]BackupStatusSource, len(instances))
	for i, inst := range instances {
		token, ok := tokens[inst.ID]
		if !ok {
			continue
		}

		key := inst.URL + "\x00" + token

		src, ok := s.clients[key]
		if !ok {
			var err error
			if src, err = s.newClient(inst.URL, token); err != nil {
				continue
			}
		}

		kept[key] = src
		out[i] = src
	}

	s.clients = kept

	return out
}

// shownJobs returns the jobs named names, in that order, leaving out names
// all lacks. No names return every job, in all's order.
func shownJobs(all []domain.BackupJob, names []string) []domain.BackupJob {
	if len(names) == 0 {
		return all
	}

	byName := make(map[string]domain.BackupJob, len(all))
	for _, j := range all {
		byName[j.Name] = j
	}

	out := make([]domain.BackupJob, 0, len(names))
	for _, name := range names {
		if j, ok := byName[name]; ok {
			out = append(out, j)
		}
	}

	return out
}

// BackupInstanceService manages the go-backup-tool instances.
type BackupInstanceService struct {
	repo BackupInstanceRepository
}

// NewBackupInstanceService creates a BackupInstanceService.
func NewBackupInstanceService(repo BackupInstanceRepository) *BackupInstanceService {
	return &BackupInstanceService{repo: repo}
}

// BackupInstancePatch is a change of an instance. A set Token replaces the
// stored one.
type BackupInstancePatch struct {
	Name  Field[string]
	URL   Field[string]
	Jobs  Field[[]string]
	Token Field[string]
}

// List returns every instance by name.
func (s *BackupInstanceService) List(ctx context.Context) ([]domain.BackupInstance, error) {
	out, err := s.repo.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing backup instances: %w", err)
	}

	return out, nil
}

// Get returns the instance with the UUID id.
func (s *BackupInstanceService) Get(ctx context.Context, id string) (domain.BackupInstance, error) {
	if err := requireID(id); err != nil {
		return domain.BackupInstance{}, err
	}

	b, err := s.repo.Get(ctx, id)
	if err != nil {
		return domain.BackupInstance{}, fmt.Errorf("loading backup instance %q: %w", id, err)
	}

	return b, nil
}

// Create adds an instance with its API token.
func (s *BackupInstanceService) Create(ctx context.Context, b domain.BackupInstance, token string) (domain.BackupInstance, error) {
	b = normalizeBackupInstance(domain.BackupInstance{Name: b.Name, URL: b.URL, Jobs: b.Jobs})
	token = strings.TrimSpace(token)

	if err := validateBackupInstance(b); err != nil {
		return domain.BackupInstance{}, err
	}

	if err := validateBackupToken(token); err != nil {
		return domain.BackupInstance{}, err
	}

	b, err := s.repo.Create(ctx, b, token)
	if err != nil {
		return domain.BackupInstance{}, fmt.Errorf("creating backup instance: %w", err)
	}

	return b, nil
}

// Update changes the instance with the UUID id.
func (s *BackupInstanceService) Update(ctx context.Context, id string, p BackupInstancePatch) (domain.BackupInstance, error) {
	if err := requireID(id); err != nil {
		return domain.BackupInstance{}, err
	}

	var token *string

	if p.Token.Set {
		t := strings.TrimSpace(p.Token.Value)
		if err := validateBackupToken(t); err != nil {
			return domain.BackupInstance{}, err
		}

		token = &t
	}

	b, err := s.repo.Update(ctx, id, func(b *domain.BackupInstance) error {
		p.Name.apply(&b.Name)
		p.URL.apply(&b.URL)
		p.Jobs.apply(&b.Jobs)
		*b = normalizeBackupInstance(*b)

		return validateBackupInstance(*b)
	}, token)
	if err != nil {
		return domain.BackupInstance{}, fmt.Errorf("updating backup instance %q: %w", id, err)
	}

	return b, nil
}

// Delete soft-deletes the instance with the UUID id and forgets its token.
func (s *BackupInstanceService) Delete(ctx context.Context, id string) error {
	if err := requireID(id); err != nil {
		return err
	}

	if err := s.repo.Delete(ctx, id); err != nil {
		return fmt.Errorf("deleting backup instance %q: %w", id, err)
	}

	return nil
}

// normalizeBackupInstance trims the URL and the job names, dropping blank
// and repeated ones.
func normalizeBackupInstance(b domain.BackupInstance) domain.BackupInstance {
	b.URL = strings.TrimSuffix(strings.TrimSpace(b.URL), "/")

	jobs := make([]string, 0, len(b.Jobs))
	for _, j := range b.Jobs {
		if j = strings.TrimSpace(j); j != "" && !slices.Contains(jobs, j) {
			jobs = append(jobs, j)
		}
	}

	b.Jobs = jobs

	return b
}

func validateBackupInstance(b domain.BackupInstance) error {
	if err := checkNotBlank("name", b.Name); err != nil {
		return err
	}

	if err := checkMaxLen("url", b.URL, maxBackupURL); err != nil {
		return err
	}

	if !isBackupURL(b.URL) {
		return fmt.Errorf("%w: url must be an https URL (http only for localhost, 127.0.0.1 or [::1]) without credentials, query or fragment", domain.ErrInvalid)
	}

	if len(b.Jobs) > maxBackupJobs {
		return fmt.Errorf("%w: at most %d jobs", domain.ErrInvalid, maxBackupJobs)
	}

	return nil
}

func validateBackupToken(token string) error {
	if token == "" {
		return fmt.Errorf("%w: token is required", domain.ErrInvalid)
	}

	return checkMaxLen("token", token, maxBackupToken)
}

// isBackupURL reports whether raw is https://host[:port][/path], or http on
// a loopback host, so the token never travels in the clear. It matches the
// CHECK of backup_instances.url.
func isBackupURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return false
	}

	switch u.Scheme {
	case "https":
		return true
	case "http":
		switch u.Hostname() {
		case "localhost", "127.0.0.1", "::1":
			return true
		}
	}

	return false
}
