package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/nils-witt/universal-go-api/internal/buildinfo"
	"github.com/nils-witt/universal-go-api/internal/config"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/servicebus"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/unitserver"
)

const (
	// discoveryServiceName is what the API announces itself as.
	discoveryServiceName = "api"
	// unitsServiceName is the service the units server announces.
	unitsServiceName = "units"
	// minTokenRequestGap spaces out token requests, so a burst of 401s or
	// announcements doesn't flood the units server.
	minTokenRequestGap = 5 * time.Second
)

// startDiscovery announces the API on the broker, and with
// cfg.Units.Discover points units at the units server it finds there, with
// a token the units server issues for this instance. Its loops are started
// with start. It does nothing without SERVICE_DISCOVERY_SECRET or AMQP_URL.
func startDiscovery(cfg config.Config, log *slog.Logger, build buildinfo.Info, units *unitserver.Client,
	start func(func(context.Context)),
) error {
	if !cfg.Discovery.Enabled() {
		return nil
	}
	if cfg.Logout.AMQPURL == "" {
		log.Warn("SERVICE_DISCOVERY_SECRET is set but AMQP_URL is not: service discovery is off")
		return nil
	}
	// The host name, not INSTANCE_ID: that changes on every start, and the
	// units server keeps one token per instance name.
	host, err := os.Hostname()
	if err != nil || host == "" {
		host = cfg.Cluster.InstanceID
	}
	bus, err := servicebus.New(servicebus.Options{
		URL:    cfg.Logout.AMQPURL,
		Secret: []byte(cfg.Discovery.Secret),
		Name:   "api discovery " + host,
		Self: servicebus.Announcement{
			Service: discoveryServiceName, InstanceID: host, Name: "api " + host,
			URL: cfg.Discovery.URL, Version: build.Version,
		},
		AnnounceInterval: cfg.Discovery.AnnounceInterval,
	})
	if err != nil {
		return fmt.Errorf("service discovery: %w", err)
	}
	if cfg.Units.Discover && units != nil {
		w := newUnitsWatcher(bus, units, cfg.Units.AllowHTTP, log)
		bus.Watch(unitsServiceName, w.observe)
		units.OnUnauthorized(w.rejected)
		start(w.run)
	}
	start(bus.Run)
	log.Info("service discovery on", "service_url", cfg.Discovery.URL, "find_units_server", cfg.Units.Discover)
	return nil
}

// tokenRequester gets a token from another service; *servicebus.Bus
// implements it.
type tokenRequester interface {
	RequestToken(ctx context.Context, service string) (string, time.Time, error)
}

// unitsEndpoint is where the found units server goes; *unitserver.Client
// implements it.
type unitsEndpoint interface {
	SetEndpoint(baseURL, token string) error
	Endpoint() string
}

// unitsWatcher keeps a unitsEndpoint pointed at the announced units server
// with a valid token: it asks for a token when the units server is first
// seen or moves, at half the token's lifetime, and after a 401.
type unitsWatcher struct {
	tokens    tokenRequester
	client    unitsEndpoint
	allowHTTP bool
	log       *slog.Logger
	now       func() time.Time

	// wake is poked (never blocking) when there may be work for run.
	wake chan struct{}

	mu        sync.Mutex
	announced string
	token     string
	// renewAt is when the token is due for renewal; zero for never.
	renewAt time.Time
	// renew asks for a new token at the next chance.
	renew bool
}

func newUnitsWatcher(tokens tokenRequester, client unitsEndpoint, allowHTTP bool, log *slog.Logger) *unitsWatcher {
	return &unitsWatcher{
		tokens: tokens, client: client, allowHTTP: allowHTTP, log: log, now: time.Now,
		wake: make(chan struct{}, 1),
	}
}

// observe takes a units server announcement. It runs on the bus's
// goroutine, so it only records it.
func (w *unitsWatcher) observe(a servicebus.Announcement) {
	if !a.IssuesTokens {
		return
	}
	u, err := unitserver.ParseURL(a.URL)
	if err == nil && u.Scheme == "http" && !w.allowHTTP {
		err = fmt.Errorf("units URL %q is plain http", a.URL)
	}
	if err != nil {
		w.log.Warn("ignored a units server announcement", "url", a.URL, "error", err, "hint", "set UNITS_ALLOW_HTTP=true for an http:// URL")
		return
	}
	w.mu.Lock()
	w.announced = u.String()
	w.mu.Unlock()
	w.poke()
}

// rejected is told of a 401 for token. A 401 for a token already replaced
// is ignored, so requests in flight during a renewal don't start another.
func (w *unitsWatcher) rejected(token string) {
	w.mu.Lock()
	current := token == w.token
	if current {
		w.renew = true
	}
	w.mu.Unlock()
	if current {
		w.poke()
	}
}

func (w *unitsWatcher) poke() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// run asks for tokens when needed until ctx is done.
func (w *unitsWatcher) run(ctx context.Context) {
	renewTimer := time.NewTimer(time.Hour)
	defer renewTimer.Stop()
	var lastRequest time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-w.wake:
		case <-renewTimer.C:
		}
		url, due := w.due()
		if !due {
			renewTimer.Reset(w.untilRenewal())
			continue
		}
		if wait := minTokenRequestGap - w.now().Sub(lastRequest); wait > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
		}
		lastRequest = w.now()
		w.refresh(ctx, url)
		renewTimer.Reset(w.untilRenewal())
	}
}

// due returns the announced URL and whether a token must be fetched for it.
func (w *unitsWatcher) due() (string, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.announced == "" {
		return "", false
	}
	renewalDue := !w.renewAt.IsZero() && !w.now().Before(w.renewAt)
	return w.announced, w.renew || renewalDue || w.token == "" || w.announced != w.client.Endpoint()
}

func (w *unitsWatcher) untilRenewal() time.Duration {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.renewAt.IsZero() {
		return time.Hour
	}
	return max(w.renewAt.Sub(w.now()), time.Second)
}

// refresh fetches a token and points the client at url with it. A failure
// is logged; the next announcement tries again.
func (w *unitsWatcher) refresh(ctx context.Context, url string) {
	token, expiresAt, err := w.tokens.RequestToken(ctx, unitsServiceName)
	if err == nil {
		err = w.client.SetEndpoint(url, token)
	}
	if err != nil {
		w.log.Warn("failed to get a units server token", "url", url, "error", err)
		return
	}
	now := w.now()
	w.mu.Lock()
	w.token = token
	w.renew = false
	w.renewAt = time.Time{}
	if !expiresAt.IsZero() {
		w.renewAt = now.Add(expiresAt.Sub(now) / 2)
	}
	w.mu.Unlock()
	w.log.Info("units server found", "url", strings.TrimSuffix(url, "/"), "token_expires_at", expiresAt)
}
