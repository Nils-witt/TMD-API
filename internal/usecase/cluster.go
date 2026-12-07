package usecase

import (
	"context"
	"log/slog"
	"sort"
	"time"

	"github.com/nils-witt/universal-go-api/internal/slicesx"
)

// Lease names of the jobs only one instance of a cluster runs at a time.
const (
	// LeaseWorkflowDue is held by the worker running the due task scanner
	// (DueScanner).
	LeaseWorkflowDue = "workflow-due"
	LeaseUserSync    = "ldap-user-sync"
)

// leaseReleaseTimeout bounds releasing a lease after its job ended.
const leaseReleaseTimeout = 5 * time.Second

// InstanceInfo describes one running instance of the API.
type InstanceInfo struct {
	ID        string    `json:"id"`
	Hostname  string    `json:"hostname"`
	Version   string    `json:"version"`
	StartedAt time.Time `json:"started_at"`
	LastSeen  time.Time `json:"last_seen"`
}

// Lease is the exclusive right, held by one instance, to run a job.
type Lease interface {
	// Lost is closed when the lease could not be kept: another instance
	// may hold it now.
	Lost() <-chan struct{}
	// Release gives the lease up, so another instance can take it at once.
	Release(ctx context.Context) error
}

// LeaseManager hands out leases shared by all instances of a cluster.
type LeaseManager interface {
	// TryAcquire takes the lease name if no instance holds it. ok is false
	// if another instance does.
	TryAcquire(ctx context.Context, name string) (lease Lease, ok bool, err error)
	// LeaseHolders returns the instance id holding each held lease.
	LeaseHolders(ctx context.Context) (map[string]string, error)
}

// InstanceRegistry knows the instances of a cluster from their heartbeats.
type InstanceRegistry interface {
	// Heartbeat announces info as alive; an instance not heard of for a
	// while is forgotten.
	Heartbeat(ctx context.Context, info InstanceInfo) error
	// Instances returns the instances alive.
	Instances(ctx context.Context) ([]InstanceInfo, error)
}

// ExclusiveJob is a job one instance of a cluster runs at a time: the one
// holding the lease Name of Leases. The others try to take it every Retry.
type ExclusiveJob struct {
	Leases LeaseManager
	Name   string
	Retry  time.Duration
	Log    *slog.Logger
}

// RunExclusive runs fn while this instance holds the lease of job, until ctx
// is done: it tries to take the lease every job.Retry, runs fn with a context
// cancelled when the lease is lost, and releases the lease when fn returns.
// Whichever instance holds the lease runs the job; when it stops or fails,
// another takes over. It is meant to run in its own goroutine.
func RunExclusive(ctx context.Context, job ExclusiveJob, fn func(context.Context)) {
	log := job.Log.With("lease", job.Name)
	for ctx.Err() == nil {
		lease, ok, err := job.Leases.TryAcquire(ctx, job.Name)
		switch {
		case err != nil:
			if ctx.Err() == nil {
				log.Warn("cluster: acquiring lease", "error", err)
			}
		case ok:
			runHolding(ctx, lease, log, fn)
		}

		select {
		case <-ctx.Done():
			return
		case <-time.After(job.Retry):
		}
	}
}

// runHolding runs fn until it returns, ctx is done or lease is lost, then
// releases lease.
func runHolding(ctx context.Context, lease Lease, log *slog.Logger, fn func(context.Context)) {
	log.Info("cluster: acquired lease, running job")

	runCtx, cancel := context.WithCancel(ctx)

	done := make(chan struct{})
	go func() {
		defer close(done)

		fn(runCtx)
	}()

	select {
	case <-lease.Lost():
		log.Warn("cluster: lost lease, stopping job")
	case <-done:
	case <-ctx.Done():
	}

	cancel()
	<-done

	relCtx, relCancel := context.WithTimeout(context.WithoutCancel(ctx), leaseReleaseTimeout)
	defer relCancel()

	if err := lease.Release(relCtx); err != nil {
		log.Warn("cluster: releasing lease", "error", err)
		return
	}

	log.Info("cluster: released lease")
}

// Heartbeat announces the instance Info to Registry every Interval, with
// the time of the clock Now.
type Heartbeat struct {
	Registry InstanceRegistry
	Info     InstanceInfo
	Interval time.Duration
	Now      func() time.Time
	Log      *slog.Logger
}

// RunHeartbeat announces the instance of hb until ctx is done. It is meant to
// run in its own goroutine.
func RunHeartbeat(ctx context.Context, hb Heartbeat) {
	t := time.NewTicker(hb.Interval)
	defer t.Stop()

	info := hb.Info
	for {
		info.LastSeen = hb.Now().UTC()
		if err := hb.Registry.Heartbeat(ctx, info); err != nil && ctx.Err() == nil {
			hb.Log.Warn("cluster: sending heartbeat", "error", err)
		}

		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// ClusterStatus is the state of the cluster as one instance sees it.
type ClusterStatus struct {
	// Self is the id of the instance answering.
	Self      string         `json:"self"`
	Instances []InstanceInfo `json:"instances"`
	// Leases maps each held lease to the id of the instance holding it.
	Leases map[string]string `json:"leases"`
}

// ClusterService reports the instances of the cluster and their leases.
type ClusterService struct {
	self     string
	registry InstanceRegistry
	leases   LeaseManager
}

// NewClusterService creates a ClusterService answering as the instance self.
func NewClusterService(self string, registry InstanceRegistry, leases LeaseManager) *ClusterService {
	return &ClusterService{self: self, registry: registry, leases: leases}
}

// Status returns the instances alive, ordered by id, and the leases held.
func (s *ClusterService) Status(ctx context.Context) (ClusterStatus, error) {
	instances, err := s.registry.Instances(ctx)
	if err != nil {
		return ClusterStatus{}, err
	}

	sort.Slice(instances, func(i, j int) bool { return instances[i].ID < instances[j].ID })

	leases, err := s.leases.LeaseHolders(ctx)
	if err != nil {
		return ClusterStatus{}, err
	}

	instances = slicesx.NonNil(instances)

	if leases == nil {
		leases = map[string]string{}
	}

	return ClusterStatus{Self: s.self, Instances: instances, Leases: leases}, nil
}
