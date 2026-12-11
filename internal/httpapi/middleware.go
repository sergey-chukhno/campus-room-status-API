package httpapi

import (
	"context"
	"crypto/subtle"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"github.com/sergey-chukhno/campus-room-status-API/internal/domain"
)

type ctxKey string

const (
	campusCtxKey ctxKey = "campus"
	maxBodyBytes int64  = 1 << 20 // 1 MiB
)

// CampusResolver resolves a campus from slug or returns the default campus.
type CampusResolver interface {
	GetBySlug(ctx context.Context, slug string) (domain.Campus, error)
	GetDefault(ctx context.Context) (domain.Campus, error)
}

func campusFromContext(ctx context.Context) (domain.Campus, bool) {
	c, ok := ctx.Value(campusCtxKey).(domain.Campus)
	return c, ok
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (sr *statusRecorder) WriteHeader(code int) {
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}

// Unwrap exposes the underlying ResponseWriter for http.ResponseController (e.g. SSE deadlines).
func (sr *statusRecorder) Unwrap() http.ResponseWriter {
	return sr.ResponseWriter
}

// Flush forwards streaming flushes (SSE) to the underlying ResponseWriter when supported.
func (sr *statusRecorder) Flush() {
	if f, ok := sr.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// RecoverMiddleware catches panics inside handlers, logs via slog.Error,
// and returns a clean 500 JSON error envelope without leaking stack traces.
func RecoverMiddleware(logger *slog.Logger, nowFn func() time.Time) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if rec := recover(); rec != nil {
					logger.Error("panic recovered in http handler",
						"method", r.Method,
						"path", r.URL.Path,
						"panic", rec,
					)
					writeError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "An unexpected internal error occurred", nowFn())
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}

// RequestLogMiddleware emits structured slog request logs without logging secrets or PII.
func RequestLogMiddleware(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
			next.ServeHTTP(rec, r)

			campusSlug := ""
			if c, ok := campusFromContext(r.Context()); ok {
				campusSlug = c.Slug
			}
			logger.Info("http request",
				"method", r.Method,
				"path", r.URL.Path,
				"status", rec.status,
				"duration_ms", time.Since(start).Milliseconds(),
				"campus", campusSlug,
			)
		})
	}
}

// BodyLimitMiddleware caps incoming request bodies at 1 MiB to protect memory.
func BodyLimitMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
		}
		next.ServeHTTP(w, r)
	})
}

// SecurityHeadersMiddleware adds baseline defensive HTTP response headers
// across all routes without breaking Swagger UI (/docs).
func SecurityHeadersMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "geolocation=(), microphone=(), camera=()")
		next.ServeHTTP(w, r)
	})
}

// CampusMiddleware resolves the target campus from ?campus=<slug> or X-Campus header,
// falling back transparently to the default campus for single-campus JVSI screens.
func CampusMiddleware(resolver CampusResolver, nowFn func() time.Time) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			slug := strings.TrimSpace(r.URL.Query().Get("campus"))
			if slug == "" {
				slug = strings.TrimSpace(r.Header.Get("X-Campus"))
			}

			var (
				campus domain.Campus
				err    error
			)
			if slug == "" {
				campus, err = resolver.GetDefault(r.Context())
			} else {
				campus, err = resolver.GetBySlug(r.Context(), slug)
			}
			if err != nil {
				writeDomainError(w, err, nowFn())
				return
			}

			ctx := context.WithValue(r.Context(), campusCtxKey, campus)
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// AdminAuthMiddleware validates X-API-Key (or Authorization: Bearer <key>)
// using constant-time comparison against configured admin keys.
func AdminAuthMiddleware(validKeys []string, nowFn func() time.Time) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			provided := strings.TrimSpace(r.Header.Get("X-API-Key"))
			if provided == "" {
				if auth := strings.TrimSpace(r.Header.Get("Authorization")); strings.HasPrefix(strings.ToLower(auth), "bearer ") {
					provided = strings.TrimSpace(auth[len("bearer "):])
				}
			}

			if provided == "" || !matchesAnyKey(provided, validKeys) {
				writeDomainError(w, domain.ErrUnauthorized, nowFn())
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func matchesAnyKey(provided string, validKeys []string) bool {
	matched := false
	for _, k := range validKeys {
		if subtle.ConstantTimeCompare([]byte(provided), []byte(k)) == 1 {
			matched = true
		}
	}
	return matched
}

type ipLimiterEntry struct {
	limiter  *rate.Limiter
	lastSeen time.Time
}

// IPRateLimiter enforces bounded per-IP token-bucket rate limiting (HTTP 429).
type IPRateLimiter struct {
	mu       sync.Mutex
	entries  map[string]*ipLimiterEntry
	rps      rate.Limit
	burst    int
	maxHosts int
}

// NewIPRateLimiter constructs a bounded per-IP rate limiter.
func NewIPRateLimiter(rps float64, burst int) *IPRateLimiter {
	return &IPRateLimiter{
		entries:  make(map[string]*ipLimiterEntry),
		rps:      rate.Limit(rps),
		burst:    burst,
		maxHosts: 4096,
	}
}

func (l *IPRateLimiter) allow(ip string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	if len(l.entries) >= l.maxHosts {
		for k, entry := range l.entries {
			if now.Sub(entry.lastSeen) > 5*time.Minute {
				delete(l.entries, k)
			}
		}
	}

	entry, ok := l.entries[ip]
	if !ok {
		entry = &ipLimiterEntry{limiter: rate.NewLimiter(l.rps, l.burst)}
		l.entries[ip] = entry
	}
	entry.lastSeen = now
	return entry.limiter.Allow()
}

// Middleware returns an HTTP middleware rejecting excess requests with 429.
func (l *IPRateLimiter) Middleware(nowFn func() time.Time) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ip := clientIP(r)
			if !l.allow(ip, nowFn()) {
				writeError(w, http.StatusTooManyRequests, "RATE_LIMIT_EXCEEDED", "Rate limit exceeded; please retry shortly", nowFn())
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	if r.RemoteAddr != "" {
		return r.RemoteAddr
	}
	return "unknown"
}
