package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/sergey-chukhno/campus-room-status-API/internal/analytics"
	"github.com/sergey-chukhno/campus-room-status-API/internal/cache"
	"github.com/sergey-chukhno/campus-room-status-API/internal/closure"
	"github.com/sergey-chukhno/campus-room-status-API/internal/config"
	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
	"github.com/sergey-chukhno/campus-room-status-API/internal/googleworkspace"
	"github.com/sergey-chukhno/campus-room-status-API/internal/httpapi"
	"github.com/sergey-chukhno/campus-room-status-API/internal/realtime"
	"github.com/sergey-chukhno/campus-room-status-API/internal/room"
	"github.com/sergey-chukhno/campus-room-status-API/internal/storage"
	"github.com/sergey-chukhno/campus-room-status-API/internal/syncer"
	"github.com/sergey-chukhno/campus-room-status-API/internal/webhook"
)

const version = "1.0.0"

func main() {
	if err := run(); err != nil {
		slog.Error("server exited with error", "error", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.LogLevel}))
	slog.SetDefault(logger)
	logger.Info("starting campus-room-status", "version", version, "config", cfg)

	rootCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// 1. Run embedded SQL migrations and open bounded PostgreSQL pool.
	if err := storage.RunMigrations(rootCtx, cfg.DatabaseURL); err != nil {
		return fmt.Errorf("run migrations: %w", err)
	}
	pool, err := storage.NewPool(rootCtx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("connect postgres: %w", err)
	}
	defer pool.Close()

	campusRepo := storage.NewCampusRepository(pool)
	overrideRepo := storage.NewOverrideRepository(pool)
	closureRepo := storage.NewClosureRepository(pool)
	analyticsRepo := storage.NewAnalyticsRepository(pool)
	webhookRepo := storage.NewWebhookRepository(pool)
	eventBroker := realtime.NewBroker()
	eventDetector := realtime.NewDetector(eventBroker, closureRepo, logger)
	closureSvc := closure.NewService(closureRepo, eventDetector.OnClosureChanged())
	recorder := analytics.NewRecorder(analyticsRepo, closureRepo, logger)
	analyticsSvc := analytics.NewService(analyticsRepo)
	webhookSvc := webhook.NewService(webhookRepo, cfg.WebhookAllowHTTPDev)
	webhookWorker := webhook.NewWorker(webhookRepo, eventBroker, logger)

	// 2. Ensure default campus exists on first boot, then load all enabled campuses.
	if _, _, err := campusRepo.EnsureDefaultCampus(rootCtx, cfg); err != nil {
		return fmt.Errorf("ensure default campus: %w", err)
	}
	campuses, err := campusRepo.List(rootCtx)
	if err != nil {
		return fmt.Errorf("list campuses: %w", err)
	}
	campusByID := make(map[string]domain.Campus, len(campuses))
	for _, c := range campuses {
		campusByID[c.ID] = c
	}

	wsConfigs, err := campusRepo.ListEnabledConfigs(rootCtx)
	if err != nil {
		return fmt.Errorf("list workspace configs: %w", err)
	}

	// 3. Build per-campus WorkspaceClient, Cache, and Syncer.
	registry := cache.NewRegistry()
	clientsByCampus := make(map[string]googleworkspace.WorkspaceClient, len(wsConfigs))
	syncers := make([]*syncer.CampusSyncer, 0, len(wsConfigs))
	enabledCampusIDs := make([]string, 0, len(wsConfigs))
	enabledCampuses := make([]domain.Campus, 0, len(wsConfigs))

	recorderHook := recorder.OnEventsSynced()
	detectorHook := eventDetector.OnEventsSynced()
	onEventsSynced := func(ctx context.Context, campus domain.Campus, meta *cache.MetadataSnapshot, prevEvents, newEvents *cache.EventsSnapshot) {
		recorderHook(ctx, campus, meta, prevEvents, newEvents)
		detectorHook(ctx, campus, meta, prevEvents, newEvents)
	}

	for _, wsCfg := range wsConfigs {
		campus, ok := campusByID[wsCfg.CampusID]
		if !ok {
			continue
		}
		client, err := googleworkspace.NewClient(rootCtx, wsCfg, cfg.GoogleHybridCalendars)
		if err != nil {
			return fmt.Errorf("init workspace client for campus %q: %w", campus.Slug, err)
		}
		clientsByCampus[campus.ID] = client
		enabledCampusIDs = append(enabledCampusIDs, campus.ID)
		enabledCampuses = append(enabledCampuses, campus)

		cc := registry.GetOrCreate(campus.ID)
		cs := syncer.NewCampusSyncer(syncer.Options{
			Campus:         campus,
			WorkspaceCfg:   wsCfg,
			Client:         client,
			Cache:          cc,
			Overrides:      overrideRepo,
			OnEventsSynced: onEventsSynced,
			Logger:         logger,
		})
		syncers = append(syncers, cs)
	}

	// 4. Startup synchronization before accepting traffic.
	mgr := syncer.NewManager(syncers...)
	startupCtx, cancelStartup := context.WithTimeout(rootCtx, 20*time.Second)
	syncErrs := mgr.SyncInitialAll(startupCtx)
	cancelStartup()
	for campusID, syncErr := range syncErrs {
		logger.Warn("initial campus sync failed; server will report unhealthy until recovery",
			"campus_id", campusID, "error", syncErr)
	}

	// 4b. Opt-in synthetic demo history seeding (forbidden when APP_ENV=production).
	if cfg.SeedDemoData {
		for _, campus := range enabledCampuses {
			if cc, ok := registry.Get(campus.ID); ok && cc.Metadata() != nil {
				seeded, seedErr := recorder.SeedDemoHistory(rootCtx, campus, cc.Metadata().Rooms)
				if seedErr != nil {
					logger.Warn("demo history seed failed", "campus_slug", campus.Slug, "error", seedErr)
				} else {
					logger.Info("seeded synthetic demo occupancy history", "campus_slug", campus.Slug, "rows", seeded)
				}
			}
		}
	}

	// 5. Launch background refresh loops and periodic analytics retention cleanup.
	mgr.StartAll(rootCtx)

	var bgWG sync.WaitGroup
	bgWG.Add(3)
	go func() {
		defer bgWG.Done()
		recorder.RunRetentionLoop(rootCtx, enabledCampusIDs, cfg.AnalyticsRetentionDays, time.Hour)
	}()
	go func() {
		defer bgWG.Done()
		webhookWorker.RunEnqueuer(rootCtx)
	}()
	go func() {
		defer bgWG.Done()
		webhookWorker.RunDispatcher(rootCtx)
	}()

	// 6. Wire HTTP API server.
	roomSvc := room.NewService(registry, closureRepo, func(campusID string) (googleworkspace.WorkspaceClient, bool) {
		c, ok := clientsByCampus[campusID]
		return c, ok
	})

	refresher := &managerMetadataRefresher{ctx: rootCtx, mgr: mgr}

	router := httpapi.NewRouter(httpapi.RouterOptions{
		Version:           version,
		Logger:            logger,
		CampusResolver:    campusRepo,
		RoomService:       roomSvc,
		ClosureService:    closureSvc,
		AnalyticsService:  analyticsSvc,
		EventBroker:       eventBroker,
		WebhookService:    webhookSvc,
		OverrideStore:     overrideRepo,
		MetadataRefresher: refresher,
		AdminAPIKeys:      cfg.AdminAPIKeys,
		RateLimitRPS:      cfg.RateLimitRPS,
		RateLimitBurst:    cfg.RateLimitBurst,
	})

	addr := fmt.Sprintf(":%d", cfg.AppPort)
	srv := httpapi.NewServer(addr, router)

	errCh := make(chan error, 1)
	go func() {
		logger.Info("http server listening", "addr", addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		stop()
		mgr.Wait()
		bgWG.Wait()
		return err
	case <-rootCtx.Done():
		logger.Info("shutdown signal received; draining connections")
	}

	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancelShutdown()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		logger.Warn("http server shutdown error", "error", err)
	}
	mgr.Wait()
	bgWG.Wait()
	logger.Info("graceful shutdown complete")
	return nil
}

type managerMetadataRefresher struct {
	ctx context.Context
	mgr *syncer.Manager
}

func (r *managerMetadataRefresher) TriggerMetadataRefresh(campusID string) {
	s, ok := r.mgr.SyncerFor(campusID)
	if !ok {
		return
	}
	go func() {
		_ = s.RefreshMetadata(r.ctx)
	}()
}
