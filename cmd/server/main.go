// Command server runs the Universal Go API.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/nils-witt/universal-go-api/internal/buildinfo"
	"github.com/nils-witt/universal-go-api/internal/config"
	httpdelivery "github.com/nils-witt/universal-go-api/internal/delivery/http"
	"github.com/nils-witt/universal-go-api/internal/delivery/http/docs"
	"github.com/nils-witt/universal-go-api/internal/delivery/http/handler"
	"github.com/nils-witt/universal-go-api/internal/domain"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/addressdir"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/blobfs"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/ldap"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/oidc"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/postgres"
	"github.com/nils-witt/universal-go-api/internal/infrastructure/tileserver"
	"github.com/nils-witt/universal-go-api/internal/usecase"
)

func main() {
	if err := run(); err != nil {
		slog.Error("server stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load(".env")
	if err != nil {
		return err
	}

	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.LogLevel}))
	slog.SetDefault(log)
	build := buildinfo.Get()
	log.Info("starting", "version", build.Version, "commit", build.Commit, "build_time", build.BuildTime)
	if os.Getenv(gin.EnvGinMode) == "" {
		gin.SetMode(gin.ReleaseMode)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	discoveryCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	verifier, err := oidc.NewVerifier(discoveryCtx, oidc.Options{
		Issuer:      cfg.OIDC.Issuer,
		Audience:    cfg.OIDC.Audience,
		GroupsClaim: cfg.OIDC.GroupsClaim,
	})
	cancel()
	if err != nil {
		return err
	}
	ep := verifier.Endpoints()

	pool, err := postgres.Open(ctx, cfg.Database.URL)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := postgres.Migrate(ctx, pool); err != nil {
		return err
	}
	if err := postgres.Verify(ctx, pool); err != nil {
		return err
	}
	users := postgres.NewUserRepository(pool)

	blobs, err := blobfs.New(cfg.Blobs.Dir)
	if err != nil {
		return err
	}
	defer func() { _ = blobs.Close() }()
	catalogs := postgres.NewCatalogRepository(pool)

	if cfg.LDAP.TLSInsecureSkipVerify {
		log.Warn("LDAP TLS certificate verification is disabled (LDAP_TLS_INSECURE_SKIP_VERIFY=true)")
	}
	directory, err := ldap.New(ldap.Options{
		URL:                cfg.LDAP.URL,
		StartTLS:           cfg.LDAP.StartTLS,
		InsecureSkipVerify: cfg.LDAP.TLSInsecureSkipVerify,
		CACertFile:         cfg.LDAP.CACertFile,
		BindDN:             cfg.LDAP.BindDN,
		BindPassword:       cfg.LDAP.BindPassword,
		BaseDN:             cfg.LDAP.BaseDN,
		UserFilter:         cfg.LDAP.UserFilter,
		IDAttr:             cfg.LDAP.IDAttr,
		UsernameAttr:       cfg.LDAP.UsernameAttr,
	})
	if err != nil {
		return err
	}
	go usecase.NewUserSync(users, directory, cfg.LDAP.SyncInterval, log).Run(ctx)

	if cfg.Authz.AdminGroup == "" {
		log.Warn("ADMIN_GROUP is not set: /api/v1/users, /api/v1/groups, /api/v1/audit-log catalog and map style changes deny all requests")
	} else {
		log.Info("admin endpoints (users, groups, audit-log, catalog and map style changes) require admin group", "admin_group", cfg.Authz.AdminGroup)
	}

	// A nil interface, not a nil *AddressLookupService, so the router leaves
	// the routes out.
	var address handler.AddressLookup
	if cfg.Address.URL != "" {
		dir, err := addressdir.New(cfg.Address.URL, cfg.Address.Token)
		if err != nil {
			return err
		}
		address = usecase.NewAddressLookupService(dir)
		log.Info("address suggestions enabled", "address_url", cfg.Address.URL)
	}

	// A nil interface, like address above.
	var overlays handler.Overlays
	if cfg.Tiles.URL != "" {
		tiles, err := tileserver.New(cfg.Tiles.URL, cfg.Tiles.Token)
		if err != nil {
			return err
		}
		overlays = usecase.NewOverlayService(tiles)
		log.Info("map overlays enabled", "tileserver_url", cfg.Tiles.URL)
	}

	docsHandler, err := docs.New(docs.Options{
		AuthorizationURL: ep.AuthorizationEndpoint,
		TokenURL:         ep.TokenEndpoint,
		ClientID:         cfg.OIDC.ClientID,
		Scopes:           cfg.OIDC.Scopes,
		ProxyAuthHeader:  cfg.ProxyAuth.Header,
	})
	if err != nil {
		return err
	}

	router, err := httpdelivery.NewRouter(httpdelivery.Deps{
		Logger:            log,
		Auth:              usecase.NewAuthService(verifier, users, directory),
		ProxyAuthHeader:   cfg.ProxyAuth.Header,
		Identity:          usecase.NewIdentityService(cfg.Authz.AdminGroup),
		Groups:            usecase.NewGroupService(postgres.NewGroupRepository(pool)),
		Users:             usecase.NewUserService(users),
		Audit:             usecase.NewAuditService(postgres.NewAuditLogRepository(pool)),
		Missions:          usecase.NewMissionService(postgres.NewMissionRepository(pool)),
		Logbook:           usecase.NewLogbookService(postgres.NewLogbookRepository(pool), blobs),
		Tasks:             usecase.NewTaskService(postgres.NewTaskRepository(pool)),
		MissionTypes:      usecase.NewMissionTypeService(postgres.NewMissionTypeRepository(pool)),
		MissionTypeGroups: usecase.NewCatalogService(catalogs, domain.CatalogMissionTypeGroups),
		LogbookTypes:      usecase.NewCatalogService(catalogs, domain.CatalogLogbookTypes),
		FileTypes:         usecase.NewCatalogService(catalogs, domain.CatalogFileTypes),
		MapStyles:         usecase.NewMapStyleService(postgres.NewMapStyleRepository(pool)),
		Layouts:           usecase.NewLayoutService(postgres.NewLayoutRepository(pool)),
		Overlays:          overlays,
		MaxUploadBytes:    cfg.Blobs.MaxUploadBytes,
		AdminGroup:        cfg.Authz.AdminGroup,
		AuthConfig: handler.AuthConfig{
			Issuer:                ep.Issuer,
			ClientID:              cfg.OIDC.ClientID,
			Audience:              cfg.OIDC.Audience,
			Scopes:                cfg.OIDC.Scopes,
			AuthorizationEndpoint: ep.AuthorizationEndpoint,
			TokenEndpoint:         ep.TokenEndpoint,
			UserinfoEndpoint:      ep.UserinfoEndpoint,
			EndSessionEndpoint:    ep.EndSessionEndpoint,
		},
		Docs:           docsHandler,
		AllowedOrigins: cfg.CORS.AllowedOrigins,
		Build:          build,
		Address:        address,
	})
	if err != nil {
		return fmt.Errorf("building router: %w", err)
	}

	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           router,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Info("listening", "addr", cfg.HTTPAddr, "issuer", cfg.OIDC.Issuer)
		errCh <- srv.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case <-ctx.Done():
	}

	log.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("graceful shutdown: %w", err)
	}
	return nil
}
