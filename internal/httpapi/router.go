package httpapi

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/sergey-chukhno/campus-room-status-API/internal/analytics"
	"github.com/sergey-chukhno/campus-room-status-API/internal/closure"
	"github.com/sergey-chukhno/campus-room-status-API/internal/realtime"
	"github.com/sergey-chukhno/campus-room-status-API/internal/room"
	"github.com/sergey-chukhno/campus-room-status-API/internal/webhook"
)

// RouterOptions configures the HTTP API router and middleware stack.
type RouterOptions struct {
	Version           string
	Logger            *slog.Logger
	CampusResolver    CampusResolver
	RoomService          *room.Service
	ClosureService       *closure.Service
	AnalyticsService     *analytics.Service
	EventBroker          *realtime.Broker
	WebhookService       *webhook.Service
	SSEHeartbeatInterval time.Duration
	OverrideStore        OverrideStore
	MetadataRefresher MetadataRefresher
	AdminAPIKeys      []string
	RateLimitRPS      float64
	RateLimitBurst    int
	NowFn             func() time.Time
}

// NewRouter builds the chi router with all mandatory /api/v1 endpoints and middleware.
func NewRouter(opts RouterOptions) http.Handler {
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	nowFn := opts.NowFn
	if nowFn == nil {
		nowFn = func() time.Time { return time.Now().UTC() }
	}
	rps := opts.RateLimitRPS
	if rps <= 0 {
		rps = 20
	}
	burst := opts.RateLimitBurst
	if burst <= 0 {
		burst = 40
	}

	h := &handlers{
		rooms:        opts.RoomService,
		closures:     opts.ClosureService,
		analytics:    opts.AnalyticsService,
		events:       opts.EventBroker,
		webhooks:     opts.WebhookService,
		sseHeartbeat: opts.SSEHeartbeatInterval,
		overrides:    opts.OverrideStore,
		refresher:    opts.MetadataRefresher,
		version:      opts.Version,
		nowFn:        nowFn,
	}

	limiter := NewIPRateLimiter(rps, burst)

	r := chi.NewRouter()
	r.Use(RecoverMiddleware(logger, nowFn))
	r.Use(SecurityHeadersMiddleware)
	r.Use(BodyLimitMiddleware)
	r.Use(limiter.Middleware(nowFn))
	r.Use(RequestLogMiddleware(logger))

	r.NotFound(notFoundHandler(nowFn))
	r.MethodNotAllowed(methodNotAllowedHandler(nowFn))

	// OpenAPI specification and interactive Swagger UI (accessible without campus/auth)
	r.Get("/openapi.yaml", serveOpenAPISpec)
	r.Get("/docs", serveSwaggerUI)
	r.Get("/docs/", serveSwaggerUI)

	r.Route("/api/v1", func(v1 chi.Router) {
		v1.Use(CampusMiddleware(opts.CampusResolver, nowFn))

		// Mandatory JVSI endpoints
		v1.Get("/buildings", h.listBuildings)
		v1.Get("/rooms", h.listRooms)
		v1.Get("/rooms/find-available", h.findAvailableRooms)
		v1.Get("/rooms/{code}", h.getRoom)
		v1.Get("/rooms/{code}/schedule", h.getRoomSchedule)
		v1.Get("/rooms/{code}/alternatives", h.suggestAlternatives)
		v1.Get("/health", h.health)

		// Analytics & explainable prediction endpoints (read-only, zero PII)
		v1.Get("/analytics/occupancy", h.getOccupancyStats)
		v1.Get("/analytics/predictions", h.getAvailabilityPrediction)
		v1.Get("/analytics/report", h.exportOccupancyReport)

		// Real-time Server-Sent Events stream (read-only, zero PII)
		v1.Get("/events/stream", h.streamEvents)

		// Admin-protected endpoints (closures & optional metadata overrides)
		v1.Route("/admin", func(admin chi.Router) {
			admin.Use(AdminAuthMiddleware(opts.AdminAPIKeys, nowFn))
			admin.Post("/closures", h.createClosure)
			admin.Get("/closures", h.listClosures)
			admin.Delete("/closures/{id}", h.deleteClosure)
			admin.Put("/overrides", h.upsertOverride)
			admin.Get("/overrides", h.listOverrides)
			admin.Delete("/overrides/{id}", h.deleteOverride)
			admin.Post("/webhooks", h.createWebhook)
			admin.Get("/webhooks", h.listWebhooks)
			admin.Delete("/webhooks/{id}", h.deleteWebhook)
			admin.Get("/webhooks/{id}/deliveries", h.listWebhookDeliveries)
		})
	})

	return r
}

// NewServer constructs an http.Server with production-safe timeouts.
func NewServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
}
