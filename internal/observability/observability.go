// Package observability exposes Prometheus metrics and pprof profiles on an
// internal listener, separate from the public API.
package observability

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/pprof"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

const namespace = "universalgoapi"

// NewRegistry returns a registry with the Go runtime and process collectors.
func NewRegistry() *prometheus.Registry {
	reg := prometheus.NewRegistry()
	reg.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))

	return reg
}

// RegisterPool exports the statistics of the database connection pool.
func RegisterPool(reg prometheus.Registerer, pool *pgxpool.Pool) error {
	return register(reg, &poolCollector{pool: pool})
}

// RegisterUp exports a gauge named name that is 1 while up reports true,
// e.g. whether the change listener is connected.
func RegisterUp(reg prometheus.Registerer, name, help string, up func() bool) error {
	return register(reg, prometheus.NewGaugeFunc(prometheus.GaugeOpts{
		Namespace: namespace, Name: name, Help: help,
	}, func() float64 {
		if up() {
			return 1
		}

		return 0
	}))
}

// LeaseHolders reports which instance holds each cluster lease.
type LeaseHolders func(ctx context.Context) (map[string]string, error)

// RegisterLeases exports, per cluster lease, whether instance holds it.
func RegisterLeases(reg prometheus.Registerer, instance string, leases []string, holders LeaseHolders) error {
	return register(reg, &leaseCollector{instance: instance, leases: leases, holders: holders})
}

func register(reg prometheus.Registerer, c prometheus.Collector) error {
	if err := reg.Register(c); err != nil {
		return fmt.Errorf("registering metrics: %w", err)
	}

	return nil
}

// Server serves /metrics and /debug/pprof/ on an internal address. It must
// not be reachable from the public network: profiles reveal internals.
type Server struct {
	srv *http.Server
	log *slog.Logger
}

// NewServer creates a Server listening on addr.
func NewServer(addr string, gatherer prometheus.Gatherer, log *slog.Logger) *Server {
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.HandlerFor(gatherer, promhttp.HandlerOpts{}))
	mux.HandleFunc("/debug/pprof/", pprof.Index)
	mux.HandleFunc("/debug/pprof/cmdline", pprof.Cmdline)
	mux.HandleFunc("/debug/pprof/profile", pprof.Profile)
	mux.HandleFunc("/debug/pprof/symbol", pprof.Symbol)
	mux.HandleFunc("/debug/pprof/trace", pprof.Trace)

	return &Server{
		srv: &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5 * time.Second},
		log: log,
	}
}

// Handler is the server's handler (for tests).
func (s *Server) Handler() http.Handler { return s.srv.Handler }

// Run serves until ctx is done, then shuts the server down.
func (s *Server) Run(ctx context.Context) {
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", s.srv.Addr)
	if err != nil {
		s.log.Error("metrics: listening", "addr", s.srv.Addr, "error", err)
		return
	}

	s.log.Info("metrics listening", "addr", ln.Addr().String())

	stop := context.AfterFunc(ctx, func() {
		shutdownCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()

		_ = s.srv.Shutdown(shutdownCtx)
	})
	defer stop()

	if err := s.srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		s.log.Error("metrics: serving", "error", err)
	}
}

// poolCollector exports pgxpool.Stat.
type poolCollector struct {
	pool *pgxpool.Pool
}

var (
	poolConns = prometheus.NewDesc(namespace+"_db_pool_connections", "Connections of the database pool by state.",
		[]string{"state"}, nil)
	poolMax      = prometheus.NewDesc(namespace+"_db_pool_max_connections", "Maximum size of the database pool.", nil, nil)
	poolAcquires = prometheus.NewDesc(namespace+"_db_pool_acquires_total", "Connections acquired from the pool.", nil, nil)
	poolWaits    = prometheus.NewDesc(namespace+"_db_pool_empty_acquires_total",
		"Acquires that waited because the pool had no idle connection.", nil, nil)
	poolWaitSeconds = prometheus.NewDesc(namespace+"_db_pool_acquire_wait_seconds_total",
		"Time spent waiting for a connection.", nil, nil)
	leaseHeld = prometheus.NewDesc(namespace+"_cluster_lease_held",
		"1 if this instance holds the cluster lease.", []string{"lease"}, nil)
	leaseScrapeError = prometheus.NewDesc(namespace+"_cluster_lease_scrape_error",
		"1 if the lease holders could not be read from Redis.", nil, nil)
)

func (c *poolCollector) Describe(ch chan<- *prometheus.Desc) {
	for _, d := range []*prometheus.Desc{poolConns, poolMax, poolAcquires, poolWaits, poolWaitSeconds} {
		ch <- d
	}
}

func (c *poolCollector) Collect(ch chan<- prometheus.Metric) {
	s := c.pool.Stat()
	ch <- prometheus.MustNewConstMetric(poolConns, prometheus.GaugeValue, float64(s.IdleConns()), "idle")

	ch <- prometheus.MustNewConstMetric(poolConns, prometheus.GaugeValue, float64(s.AcquiredConns()), "acquired")

	ch <- prometheus.MustNewConstMetric(poolConns, prometheus.GaugeValue, float64(s.ConstructingConns()), "constructing")

	ch <- prometheus.MustNewConstMetric(poolMax, prometheus.GaugeValue, float64(s.MaxConns()))

	ch <- prometheus.MustNewConstMetric(poolAcquires, prometheus.CounterValue, float64(s.AcquireCount()))

	ch <- prometheus.MustNewConstMetric(poolWaits, prometheus.CounterValue, float64(s.EmptyAcquireCount()))

	ch <- prometheus.MustNewConstMetric(poolWaitSeconds, prometheus.CounterValue, s.AcquireDuration().Seconds())
}

// leaseCollector reads the lease holders from Redis on each scrape.
type leaseCollector struct {
	instance string
	leases   []string
	holders  LeaseHolders
}

func (c *leaseCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- leaseHeld

	ch <- leaseScrapeError
}

func (c *leaseCollector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	holders, err := c.holders(ctx)

	failed := 0.0
	if err != nil {
		failed = 1
	}

	ch <- prometheus.MustNewConstMetric(leaseScrapeError, prometheus.GaugeValue, failed)

	if err != nil {
		return
	}

	for _, name := range c.leases {
		held := 0.0
		if holders[name] == c.instance {
			held = 1
		}

		ch <- prometheus.MustNewConstMetric(leaseHeld, prometheus.GaugeValue, held, name)
	}
}
