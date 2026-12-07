package usecase

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// ConnectionsChangeType is announced on the ChangeFeed when a checked
// service's connection state changes. It is not a table: the states live in
// memory only. The units server's connection is announced as UnitsChangeType.
const ConnectionsChangeType = "connections"

const (
	// connectionCheckInterval is how often each checked service is probed.
	connectionCheckInterval = 30 * time.Second
	// connectionCheckTimeout bounds one probe.
	connectionCheckTimeout = 5 * time.Second
)

// HealthChecker probes an external service.
type HealthChecker interface {
	// Ping fails unless the service answers its health check; a
	// *ServiceStatusError when it answered with a status other than 2xx.
	Ping(ctx context.Context) error
}

// ServiceStatusError is a health check answered with a status other than
// 2xx.
type ServiceStatusError struct {
	Status int
}

func (e *ServiceStatusError) Error() string {
	return fmt.Sprintf("health check answered %d", e.Status)
}

// VersionReporter is a service that tells its version. A checked service
// implementing it reports it after each successful check.
type VersionReporter interface {
	Version(ctx context.Context) (string, error)
}

// ReleaseVersion is how a build is shown: its release tag, else its short
// commit, else empty.
func ReleaseVersion(version, commit string) string {
	version = strings.TrimSpace(version)
	if version != "" && version != "dev" && version != "unknown" {
		return version
	}

	commit = strings.TrimSpace(commit)
	if len(commit) > shortCommit {
		commit = commit[:shortCommit]
	}

	return commit
}

const shortCommit = 7

// LiveConnection is a connection kept open by the API, such as the units
// server's event stream.
type LiveConnection interface {
	// ConnectionState reports whether it is open, and since when.
	ConnectionState() (connected bool, since time.Time)
}

type checkedService struct {
	name    string
	checker HealthChecker
	state   domain.ServiceConnection
}

// ConnectionMonitor reports the API instance's connections to the configured
// external services: the units server's live stream as it is, and the other
// services by probing them periodically. Every API instance runs its own.
// Register the services before Run; it is safe for concurrent use after.
type ConnectionMonitor struct {
	changes *ChangeFeed
	log     *slog.Logger
	now     func() time.Time

	units        LiveConnection
	unitsVersion VersionReporter

	mu      sync.RWMutex
	checked []*checkedService
	// unitsVer is the units server's version from the last check.
	unitsVer string
}

// NewConnectionMonitor returns a monitor that announces changes on changes.
func NewConnectionMonitor(changes *ChangeFeed, log *slog.Logger) *ConnectionMonitor {
	return &ConnectionMonitor{changes: changes, log: log, now: time.Now}
}

// WatchUnits reports the units server's connection from units, and its
// version from version (nil: none) while it is connected.
func (m *ConnectionMonitor) WatchUnits(units LiveConnection, version VersionReporter) {
	m.units = units
	m.unitsVersion = version
}

// Watch probes the service name with checker.
func (m *ConnectionMonitor) Watch(name string, checker HealthChecker) {
	m.checked = append(m.checked, &checkedService{
		name: name, checker: checker,
		state: domain.ServiceConnection{Service: name, State: domain.ConnectionPending, Since: m.now().UTC()},
	})
}

// Run probes the checked services at once and then periodically until ctx
// is done. It is meant to run in its own goroutine.
func (m *ConnectionMonitor) Run(ctx context.Context) {
	if len(m.checked) == 0 && m.unitsVersion == nil {
		return
	}

	ticker := time.NewTicker(connectionCheckInterval)
	defer ticker.Stop()

	for {
		m.checkAll(ctx)

		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// checkAll probes every checked service concurrently, so a slow one does not
// delay the others, and announces the changes once. A service that answers
// and reports a version is asked for it, too; failing to tell it never marks
// the service down.
func (m *ConnectionMonitor) checkAll(ctx context.Context) {
	probes, units := m.probeAll(ctx)
	if ctx.Err() != nil {
		return
	}

	if m.record(probes, units) {
		m.changes.Publish(ConnectionsChangeType)
	}
}

// probe is the outcome of probing a service: err from its health check, and
// its version if it answered and told it (versionKnown).
type probe struct {
	err          error
	version      string
	versionKnown bool
}

// probeAll probes the checked services, one probe per m.checked, and asks the
// units server for its version while it is connected.
func (m *ConnectionMonitor) probeAll(ctx context.Context) (probes []probe, units probe) {
	probes = make([]probe, len(m.checked))

	var wg sync.WaitGroup
	for i, s := range m.checked {
		wg.Go(func() { probes[i] = m.probeService(ctx, s) })
	}

	if m.unitsVersion != nil && m.units != nil {
		if connected, _ := m.units.ConnectionState(); connected {
			wg.Go(func() { units.version, units.versionKnown = m.version(ctx, domain.ServiceUnits, m.unitsVersion) })
		}
	}

	wg.Wait()

	return probes, units
}

func (m *ConnectionMonitor) probeService(ctx context.Context, s *checkedService) probe {
	pingCtx, cancel := context.WithTimeout(ctx, connectionCheckTimeout)
	defer cancel()

	var p probe
	if p.err = s.checker.Ping(pingCtx); p.err == nil {
		p.version, p.versionKnown = m.version(ctx, s.name, s.checker)
	}

	return p
}

// record stores the probes of the services and the units server's version,
// and reports whether anything changed. While the units stream is down, or
// a version could not be read, the last one stays known.
func (m *ConnectionMonitor) record(probes []probe, units probe) bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	changed := units.versionKnown && units.version != m.unitsVer
	if units.versionKnown {
		m.unitsVer = units.version
	}

	at := m.now().UTC()
	for i, s := range m.checked {
		if m.recordService(s, probes[i], at) {
			changed = true
		}
	}

	return changed
}

// recordService stores the probe p of s, made at at, and reports whether its
// state or version changed.
func (m *ConnectionMonitor) recordService(s *checkedService, p probe, at time.Time) bool {
	next := domain.ServiceConnection{Service: s.name, State: domain.ConnectionUp, Version: s.state.Version}
	if p.versionKnown {
		next.Version = p.version
	}

	if p.err != nil {
		next.State, next.Error = domain.ConnectionDown, connectionErrorReason(p.err)
	}

	if next.State == s.state.State && next.Error == s.state.Error {
		changed := next.Version != s.state.Version
		s.state.Version = next.Version

		return changed
	}

	switch {
	case next.State == domain.ConnectionDown:
		m.log.Warn("service health check failed", "service", s.name, "error", p.err)
	case s.state.State == domain.ConnectionDown:
		m.log.Info("service reachable again", "service", s.name)
	}

	next.Since = at
	s.state = next

	return true
}

// version asks checker for its version if it reports one; known is false
// when it does not or could not tell, so the last one stays.
func (m *ConnectionMonitor) version(ctx context.Context, name string, checker any) (v string, known bool) {
	reporter, ok := checker.(VersionReporter)
	if !ok {
		return "", false
	}

	vCtx, cancel := context.WithTimeout(ctx, connectionCheckTimeout)
	defer cancel()

	v, err := reporter.Version(vCtx)
	if err != nil {
		m.log.Debug("service version unknown", "service", name, "error", err)
		return "", false
	}

	return v, true
}

// connectionErrorReason is a short reason for err that names no hosts.
func connectionErrorReason(err error) string {
	var status *ServiceStatusError
	switch {
	case errors.As(err, &status):
		return fmt.Sprintf("answered %d", status.Status)
	case errors.Is(err, context.DeadlineExceeded):
		return "timed out"
	default:
		return "unreachable"
	}
}

// Connections returns the configured services' connections: the units
// server first, then the checked services in the order they were added.
func (m *ConnectionMonitor) Connections() []domain.ServiceConnection {
	out := make([]domain.ServiceConnection, 0, len(m.checked)+1)
	if m.units != nil {
		connected, since := m.units.ConnectionState()

		c := domain.ServiceConnection{Service: domain.ServiceUnits, State: domain.ConnectionDown, Since: since.UTC()}
		if connected {
			c.State = domain.ConnectionUp
		}

		m.mu.RLock()
		c.Version = m.unitsVer
		m.mu.RUnlock()

		out = append(out, c)
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	for _, s := range m.checked {
		out = append(out, s.state)
	}

	return out
}
