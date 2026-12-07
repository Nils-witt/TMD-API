package observability

import (
	"context"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/nils-witt/universal-go-api/internal/domain"
)

// InboxSources are what the worker inbox metrics read: the inbox's state,
// shared by every worker, and this worker's counts.
type InboxSources struct {
	// Stats sums up the inbox; read on each scrape.
	Stats func(ctx context.Context) (domain.InboxStats, error)
	// Rows returns the rows this worker completed, failed and lost the
	// claim of.
	Rows func() (completed, failed, claimsLost int64)
	// Runs returns the workflow runs that succeeded and failed.
	Runs func() (succeeded, failed int64)
}

var (
	inboxRows = prometheus.NewDesc(prometheus.BuildFQName(namespace, "worker_inbox", "rows"),
		"Rows of the worker inbox by status (the same on every worker).", []string{"status"}, nil)
	inboxOldest = prometheus.NewDesc(prometheus.BuildFQName(namespace, "worker_inbox", "oldest_seconds"),
		"Age of the oldest row neither handled nor failed; 0 if there is none.", nil, nil)
	inboxScrapeError = prometheus.NewDesc(prometheus.BuildFQName(namespace, "worker_inbox", "scrape_error"),
		"1 if the worker inbox could not be read for this scrape.", nil, nil)
	inboxHandled = prometheus.NewDesc(prometheus.BuildFQName(namespace, "worker_inbox", "handled_total"),
		"Rows this worker handled, by result: completed, failed, claim_lost.", []string{"result"}, nil)
	workflowRuns = prometheus.NewDesc(prometheus.BuildFQName(namespace, "workflow", "runs_total"),
		"Workflow runs of this worker, by result: succeeded, failed.", []string{"result"}, nil)
)

// RegisterInbox exports the worker inbox metrics.
func RegisterInbox(reg prometheus.Registerer, src InboxSources) error {
	return register(reg, &inboxCollector{src: src, now: time.Now})
}

type inboxCollector struct {
	src InboxSources
	now func() time.Time
}

func (c *inboxCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- inboxRows

	ch <- inboxOldest

	ch <- inboxScrapeError

	ch <- inboxHandled

	ch <- workflowRuns
}

func (c *inboxCollector) Collect(ch chan<- prometheus.Metric) {
	completed, failed, lost := c.src.Rows()
	ch <- prometheus.MustNewConstMetric(inboxHandled, prometheus.CounterValue, float64(completed), "completed")

	ch <- prometheus.MustNewConstMetric(inboxHandled, prometheus.CounterValue, float64(failed), "failed")

	ch <- prometheus.MustNewConstMetric(inboxHandled, prometheus.CounterValue, float64(lost), "claim_lost")

	succeeded, runsFailed := c.src.Runs()
	ch <- prometheus.MustNewConstMetric(workflowRuns, prometheus.CounterValue, float64(succeeded), "succeeded")

	ch <- prometheus.MustNewConstMetric(workflowRuns, prometheus.CounterValue, float64(runsFailed), "failed")

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	stats, err := c.src.Stats(ctx)
	if err != nil {
		ch <- prometheus.MustNewConstMetric(inboxScrapeError, prometheus.GaugeValue, 1)
		return
	}

	ch <- prometheus.MustNewConstMetric(inboxScrapeError, prometheus.GaugeValue, 0)

	ch <- prometheus.MustNewConstMetric(inboxRows, prometheus.GaugeValue, float64(stats.Pending), "pending")

	ch <- prometheus.MustNewConstMetric(inboxRows, prometheus.GaugeValue, float64(stats.Claimed), "claimed")

	ch <- prometheus.MustNewConstMetric(inboxRows, prometheus.GaugeValue, float64(stats.Failed), "failed")

	oldest := 0.0
	if stats.OldestOutstanding != nil {
		oldest = max(0, c.now().Sub(*stats.OldestOutstanding).Seconds())
	}

	ch <- prometheus.MustNewConstMetric(inboxOldest, prometheus.GaugeValue, oldest)
}
