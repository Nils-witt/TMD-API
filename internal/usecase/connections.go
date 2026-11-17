package usecase

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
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

	units LiveConnection

	mu      sync.RWMutex
	checked []*checkedService
}

// NewConnectionMonitor returns a monitor that announces changes on changes.
func NewConnectionMonitor(changes *ChangeFeed, log *slog.Logger) *ConnectionMonitor {
	return &ConnectionMonitor{changes: changes, log: log, now: time.Now}
}

// WatchUnits reports the units server's connection from units.
func (m *ConnectionMonitor) WatchUnits(units LiveConnection) {
	m.units = units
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
	if len(m.checked) == 0 {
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
// delay the others, and announces the changes once.
func (m *ConnectionMonitor) checkAll(ctx context.Context) {
	results := make([]error, len(m.checked))
	var wg sync.WaitGroup
	for i, s := range m.checked {
		wg.Go(func() {
			pingCtx, cancel := context.WithTimeout(ctx, connectionCheckTimeout)
			defer cancel()
			results[i] = s.checker.Ping(pingCtx)
		})
	}
	wg.Wait()
	if ctx.Err() != nil {
		return
	}

	changed := false
	at := m.now().UTC()
	m.mu.Lock()
	for i, s := range m.checked {
		next := domain.ServiceConnection{Service: s.name, State: domain.ConnectionUp}
		if err := results[i]; err != nil {
			next.State, next.Error = domain.ConnectionDown, connectionErrorReason(err)
		}
		if next.State == s.state.State && next.Error == s.state.Error {
			continue
		}
		if next.State == domain.ConnectionDown {
			m.log.Warn("service health check failed", "service", s.name, "error", results[i])
		} else if s.state.State == domain.ConnectionDown {
			m.log.Info("service reachable again", "service", s.name)
		}
		next.Since = at
		s.state = next
		changed = true
	}
	m.mu.Unlock()
	if changed {
		m.changes.Publish(ConnectionsChangeType)
	}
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
		out = append(out, c)
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, s := range m.checked {
		out = append(out, s.state)
	}
	return out
}
