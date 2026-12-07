package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/nils-witt/universal-go-api/internal/buildinfo"
	"github.com/nils-witt/universal-go-api/internal/config"
	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/postgres"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/rediscluster"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/unitserver"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/webhook"
	"github.com/nils-witt/universal-go-api/internal/observability"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

// infra is what run opened for the worker. start runs a background job
// until shutdown.
type infra struct {
	cfg   config.WorkerConfig
	log   *slog.Logger
	pool  *pgxpool.Pool
	redis *redis.Client
	start func(func(context.Context))
}

// buildWorker wires the use cases the workflows act through, starts the
// inbox worker, and returns what its metrics read.
func buildWorker(in infra) (observability.InboxSources, error) {
	pool := in.pool
	stream := rediscluster.NewInboxStream(in.redis, in.cfg.Cluster.KeyPrefix)
	// The workflows' changes write inbox rows too: hand them on.
	postgres.SetInboxPublisher(pool, stream)

	missions := postgres.NewMissionRepository(pool)
	tasks := postgres.NewTaskRepository(pool)
	missionUnits := postgres.NewMissionUnitRepository(pool)
	patients := postgres.NewPatientRepository(pool)
	workflows := postgres.NewWorkflowRepository(pool)
	inbox := postgres.NewInboxRepository(pool)

	units, err := startUnitFeed(in)
	if err != nil {
		return observability.InboxSources{}, err
	}

	logbookSvc := usecase.NewLogbookService(postgres.NewLogbookRepository(pool), missions, noBlobs{})
	tasksSvc := usecase.NewTaskService(tasks, missions)
	tasksSvc.SetActions(taskActions(in.cfg.TaskActions, logbookSvc, in.log))

	var lookup usecase.UnitLookup

	services := usecase.WorkflowServices{
		Missions: usecase.NewMissionService(missions), Logbook: logbookSvc, Tasks: tasksSvc,
		Patients: usecase.NewPatientService(patients),
	}
	if units != nil {
		// Assigned only when set: a nil *UnitFeed in an interface would
		// not be nil.
		lookup, services.UnitAlarms = units, units
	}

	missionUnitsSvc := usecase.NewMissionUnitService(missionUnits, missions, lookup)
	missionUnitsSvc.SetUnitScopes(postgres.NewUnitScopeRepository(pool))
	services.MissionUnits = missionUnitsSvc

	c := in.cfg.Inbox
	worker := usecase.NewInboxWorker(inbox, stream, usecase.InboxWorkerConfig{
		ID: in.cfg.Cluster.InstanceID, Concurrency: c.Concurrency, ClaimTTL: c.ClaimTTL,
		StaleInterval: c.StaleInterval, StaleAge: c.StaleAge, FailedRetention: c.FailedRetention,
	}, in.log)
	handler := usecase.NewWorkflowInboxHandler(usecase.WorkflowInboxDeps{
		Workflows: workflows, Store: inbox, Missions: missions, Tasks: tasks, Units: missionUnits, Patients: patients,
		Lookup: lookup, Services: services, Log: in.log,
	})
	worker.Handle(domain.InboxKindWorkflowPrefix, handler)
	in.start(worker.Run)
	startDueScanner(in, workflows, inbox)

	return observability.InboxSources{
		Stats: inbox.Stats,
		Rows: func() (int64, int64, int64) {
			c := worker.Counts()
			return c.Completed, c.Failed, c.ClaimsLost
		},
		Runs: handler.RunCounts,
	}, nil
}

// startDueScanner records the tasks becoming due, on whichever worker holds
// the lease. It learns of changed tasks from the database's change
// notifications.
func startDueScanner(in infra, tasks usecase.DueTaskStore, inbox usecase.InboxStore) {
	c := in.cfg.Cluster
	changes := usecase.NewChangeFeed()
	in.start(postgres.NewChangeListener(in.pool, changes, in.log).Run)
	scanner := usecase.NewDueScanner(tasks, inbox, rediscluster.NewDueState(in.redis, c.KeyPrefix), changes, in.log)
	leases := rediscluster.NewLeaseManager(in.redis, c.KeyPrefix, c.InstanceID, c.LeaseTTL)
	in.start(func(ctx context.Context) {
		usecase.RunExclusive(ctx, usecase.ExclusiveJob{
			Leases: leases, Name: usecase.LeaseWorkflowDue, Retry: c.LeaseTTL / leaseRenewDivisor, Log: in.log,
		}, scanner.Run)
	})
}

// leaseRenewDivisor sets how often the due scanner's lease is taken or
// renewed: several times per TTL, as the API does.
const leaseRenewDivisor = 3

// startUnitFeed follows the units server, if configured, for the units the
// workflows read and alarm; nil without one.
func startUnitFeed(in infra) (*usecase.UnitFeed, error) {
	if in.cfg.Units.URL == "" {
		in.log.Info("UNITS_URL is not set: workflows cannot alarm units, and see no unit details")
		return nil, nil
	}

	src, err := unitserver.New(in.cfg.Units.URL, in.cfg.Units.Token)
	if err != nil {
		return nil, err
	}

	feed := usecase.NewUnitFeed(src, usecase.NewChangeFeed(), in.log)
	in.start(feed.Run)
	in.log.Info("units enabled", "units_url", in.cfg.Units.URL)

	return feed, nil
}

// taskActions are the actions of the tasks workflows create: webhooks.
func taskActions(ta config.TaskActions, logbook *usecase.LogbookService, log *slog.Logger) usecase.TaskActions {
	return usecase.TaskActions{
		Executors: map[string]usecase.TaskActionExecutor{
			domain.TaskActionKindWebhook: webhook.New(webhook.Options{
				Timeout:      ta.WebhookTimeout,
				AllowPrivate: ta.WebhookAllowPrivate,
				AllowedHosts: ta.WebhookAllowedHosts,
				UserAgent:    "universal-go-api-worker/" + buildinfo.Get().Version,
			}),
		},
		Logbook:    logbook,
		StaleAfter: ta.WebhookTimeout + time.Minute,
		Log:        log,
	}
}

// errNoBlobs is returned by noBlobs.
var errNoBlobs = errors.New("the worker stores no files")

// noBlobs is the blob store of the worker: workflows add log entries
// without files, so it needs none.
type noBlobs struct{}

func (noBlobs) Put(context.Context, io.Reader) (string, int64, error) { return "", 0, errNoBlobs }

func (noBlobs) Open(context.Context, string) (io.ReadSeekCloser, error) { return nil, errNoBlobs }
