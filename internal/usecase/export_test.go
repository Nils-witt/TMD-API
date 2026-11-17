package usecase

import "context"

// CheckAll probes the checked services once, as Run does periodically.
func (m *ConnectionMonitor) CheckAll(ctx context.Context) { m.checkAll(ctx) }
