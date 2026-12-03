package httpapi

import (
	"log/slog"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/sergey-chukhno/campus-room-status-API/internal/room"
)

// RouterOptions configures the HTTP API router and middleware stack.
type RouterOptions struct {
	Version        string
	Logger         *slog.Logger
	CampusResolver CampusResolver
	RoomService    *room.Service
	AdminAPIKeys   []string
	RateLimitRPS   float64
	RateLimitBurst int
	NowFn          func() time.Time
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
		rooms:   opts.RoomService,
		version: opts.Version,
		nowFn:   nowFn,
	}

	limiter := NewIPRateLimiter(rps, burst)

	r := chi.NewRouter()
	r.Use(RecoverMiddleware(logger, nowFn))
	r.Use(BodyLimitMiddleware)
	r.Use(limiter.Middleware(nowFn))
	r.Use(RequestLogMiddleware(logger))

	r.NotFound(notFoundHandler(nowFn))
	r.MethodNotAllowed(methodNotAllowedHandler(nowFn))

	r.Route("/api/v1", func(v1 chi.Router) {
		v1.Use(CampusMiddleware(opts.CampusResolver, nowFn))

		// Mandatory JVSI endpoints
		v1.Get("/buildings", h.listBuildings)
		v1.Get("/rooms", h.listRooms)
		v1.Get("/rooms/{code}", h.getRoom)
		v1.Get("/rooms/{code}/schedule", h.getRoomSchedule)
		v1.Get("/health", h.health)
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
