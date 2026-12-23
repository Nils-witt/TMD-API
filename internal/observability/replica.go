package observability

import (
	"context"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"nilswitt.dev/tmd-kit/replica"
)

var (
	replicaPosition = prometheus.NewDesc(namespace+"_replica_position",
		"The newest batch of the change log this instance has.", nil, nil)
	replicaSynced = prometheus.NewDesc(namespace+"_replica_synced_timestamp_seconds",
		"When this instance last had everything the cloud had; the cloud always has.", nil, nil)
	replicaScrapeError = prometheus.NewDesc(namespace+"_replica_scrape_error",
		"1 if the state of the change log could not be read.", nil, nil)
	cacheLag = prometheus.NewDesc(namespace+"_replica_cache_lag_batches",
		"Batches of the change log a cache lacked when it last asked this instance.", []string{"server_id"}, nil)
	cacheSeen = prometheus.NewDesc(namespace+"_replica_cache_last_request_timestamp_seconds",
		"When a cache last asked this instance for changes.", []string{"server_id"}, nil)
)

// ReplicaCaches remembers how far the read-only caches are. The nil
// *ReplicaCaches remembers nothing.
type ReplicaCaches struct {
	mu   sync.Mutex
	seen map[string]cacheRequest
}

type cacheRequest struct {
	epoch    string
	position int64
	at       time.Time
}

// Seen records a cache's request (replica.HandlerOptions.OnRequest).
func (c *ReplicaCaches) Seen(_ context.Context, id, epoch string, position int64) {
	if c == nil {
		return
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	if c.seen == nil {
		c.seen = map[string]cacheRequest{}
	}

	c.seen[id] = cacheRequest{epoch: epoch, position: position, at: time.Now()}
}

// RegisterReplica exports the state of the change log and of the caches that
// follow this instance.
func RegisterReplica(reg prometheus.Registerer, status func(context.Context) (replica.Status, error), caches *ReplicaCaches) error {
	return register(reg, &replicaCollector{status: status, caches: caches})
}

type replicaCollector struct {
	status func(context.Context) (replica.Status, error)
	caches *ReplicaCaches
}

func (c *replicaCollector) Describe(ch chan<- *prometheus.Desc) {
	for _, d := range []*prometheus.Desc{replicaPosition, replicaSynced, replicaScrapeError, cacheLag, cacheSeen} {
		ch <- d
	}
}

func (c *replicaCollector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	st, err := c.status(ctx)
	if err != nil {
		ch <- prometheus.MustNewConstMetric(replicaScrapeError, prometheus.GaugeValue, 1)

		return
	}

	ch <- prometheus.MustNewConstMetric(replicaScrapeError, prometheus.GaugeValue, 0)

	ch <- prometheus.MustNewConstMetric(replicaPosition, prometheus.GaugeValue, float64(st.Position))

	// A cache without data was never in sync.
	if !st.SyncedAt.IsZero() {
		ch <- prometheus.MustNewConstMetric(replicaSynced, prometheus.GaugeValue, unixSeconds(st.SyncedAt))
	}

	c.caches.mu.Lock()
	defer c.caches.mu.Unlock()

	for id, r := range c.caches.seen {
		lag := st.Position
		// Of another epoch it has nothing that counts.
		if r.epoch == st.Epoch {
			lag = max(0, st.Position-r.position)
		}

		ch <- prometheus.MustNewConstMetric(cacheLag, prometheus.GaugeValue, float64(lag), id)

		ch <- prometheus.MustNewConstMetric(cacheSeen, prometheus.GaugeValue, unixSeconds(r.at), id)
	}
}

func unixSeconds(t time.Time) float64 { return float64(t.UnixMilli()) / 1000 }
