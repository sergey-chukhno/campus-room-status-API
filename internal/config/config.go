package config

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"
)

const (
	MinMetadataTTL = 1 * time.Hour
	MinEventsTTL   = 1 * time.Minute
	MaxEventsTTL   = 5 * time.Minute
)

// ProviderMode defines how Google Workspace resources and events are sourced.
type ProviderMode string

const (
	ProviderModeFake   ProviderMode = "fake"
	ProviderModeHybrid ProviderMode = "hybrid"
	ProviderModeGoogle ProviderMode = "google"
)

// Config holds validated runtime configuration for the application.
type Config struct {
	AppEnv   string
	AppPort  int
	LogLevel slog.Level

	DatabaseURL  string
	AdminAPIKeys []string

	GoogleProviderMode        ProviderMode
	GoogleCredentialsPath     string
	GoogleDelegatedAdminEmail string
	GoogleCustomerID          string
	GoogleHybridCalendars     map[string]string

	CacheMetadataTTL time.Duration
	CacheEventsTTL   time.Duration

	AnalyticsRetentionDays int
	SeedDemoData           bool

	RateLimitRPS        float64
	RateLimitBurst      int
	WebhookAllowHTTPDev bool
}

// Load reads and validates configuration from process environment variables.
func Load() (Config, error) {
	return LoadFromLookup(os.LookupEnv)
}

// LoadFromLookup reads and validates configuration using a custom lookup function.
// This allows deterministic unit testing without mutating process environment state.
func LoadFromLookup(lookup func(string) (string, bool)) (Config, error) {
	var errs []error

	getString := func(key, fallback string) string {
		if v, ok := lookup(key); ok {
			trimmed := strings.TrimSpace(v)
			if trimmed != "" {
				return trimmed
			}
		}
		return fallback
	}

	cfg := Config{
		AppEnv:                    strings.ToLower(getString("APP_ENV", "development")),
		DatabaseURL:               getString("DATABASE_URL", ""),
		GoogleProviderMode:        ProviderMode(strings.ToLower(getString("GOOGLE_PROVIDER_MODE", string(ProviderModeFake)))),
		GoogleCredentialsPath:     getString("GOOGLE_APPLICATION_CREDENTIALS", ""),
		GoogleDelegatedAdminEmail: getString("GOOGLE_DELEGATED_ADMIN_EMAIL", ""),
		GoogleCustomerID:          getString("GOOGLE_CUSTOMER_ID", "my_customer"),
	}

	// APP_ENV
	switch cfg.AppEnv {
	case "development", "staging", "production", "test":
	default:
		errs = append(errs, fmt.Errorf("APP_ENV must be one of development, staging, production, test; got %q", cfg.AppEnv))
	}

	// APP_PORT
	portStr := getString("APP_PORT", "8080")
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		errs = append(errs, fmt.Errorf("APP_PORT must be an integer between 1 and 65535; got %q", portStr))
	} else {
		cfg.AppPort = port
	}

	// LOG_LEVEL
	logLevelStr := strings.ToLower(getString("LOG_LEVEL", "info"))
	switch logLevelStr {
	case "debug":
		cfg.LogLevel = slog.LevelDebug
	case "info":
		cfg.LogLevel = slog.LevelInfo
	case "warn", "warning":
		cfg.LogLevel = slog.LevelWarn
	case "error":
		cfg.LogLevel = slog.LevelError
	default:
		errs = append(errs, fmt.Errorf("LOG_LEVEL must be one of debug, info, warn, error; got %q", logLevelStr))
	}

	// DATABASE_URL
	if cfg.DatabaseURL == "" {
		errs = append(errs, errors.New("DATABASE_URL is required"))
	}

	// ADMIN_API_KEYS
	rawKeys := getString("ADMIN_API_KEYS", "")
	if rawKeys == "" {
		errs = append(errs, errors.New("ADMIN_API_KEYS is required"))
	} else {
		for _, part := range strings.Split(rawKeys, ",") {
			if k := strings.TrimSpace(part); k != "" {
				cfg.AdminAPIKeys = append(cfg.AdminAPIKeys, k)
			}
		}
		if len(cfg.AdminAPIKeys) == 0 {
			errs = append(errs, errors.New("ADMIN_API_KEYS must contain at least one non-empty key"))
		}
	}

	// GOOGLE_PROVIDER_MODE
	switch cfg.GoogleProviderMode {
	case ProviderModeFake:
	case ProviderModeHybrid, ProviderModeGoogle:
		if cfg.GoogleCredentialsPath == "" {
			errs = append(errs, fmt.Errorf("GOOGLE_APPLICATION_CREDENTIALS is required when GOOGLE_PROVIDER_MODE=%s", cfg.GoogleProviderMode))
		}
	default:
		errs = append(errs, fmt.Errorf("GOOGLE_PROVIDER_MODE must be one of fake, hybrid, google; got %q", cfg.GoogleProviderMode))
	}

	// GOOGLE_HYBRID_CALENDARS (optional CODE=calendarId comma-separated pairs)
	cfg.GoogleHybridCalendars = make(map[string]string)
	if rawHybrid := getString("GOOGLE_HYBRID_CALENDARS", ""); rawHybrid != "" {
		for _, pair := range strings.Split(rawHybrid, ",") {
			pair = strings.TrimSpace(pair)
			if pair == "" {
				continue
			}
			code, calID, ok := strings.Cut(pair, "=")
			code = strings.TrimSpace(code)
			calID = strings.TrimSpace(calID)
			if !ok || code == "" || calID == "" {
				errs = append(errs, fmt.Errorf("GOOGLE_HYBRID_CALENDARS invalid entry %q; expected ROOM_CODE=calendar_id", pair))
				continue
			}
			cfg.GoogleHybridCalendars[code] = calID
		}
	}

	// CACHE_METADATA_TTL (>= 1h)
	metaTTLStr := getString("CACHE_METADATA_TTL", "60m")
	metaTTL, err := time.ParseDuration(metaTTLStr)
	if err != nil {
		errs = append(errs, fmt.Errorf("CACHE_METADATA_TTL invalid duration %q: %w", metaTTLStr, err))
	} else if metaTTL < MinMetadataTTL {
		errs = append(errs, fmt.Errorf("CACHE_METADATA_TTL must be at least %s; got %s", MinMetadataTTL, metaTTL))
	} else {
		cfg.CacheMetadataTTL = metaTTL
	}

	// CACHE_EVENTS_TTL (1m..5m)
	eventsTTLStr := getString("CACHE_EVENTS_TTL", "2m")
	eventsTTL, err := time.ParseDuration(eventsTTLStr)
	if err != nil {
		errs = append(errs, fmt.Errorf("CACHE_EVENTS_TTL invalid duration %q: %w", eventsTTLStr, err))
	} else if eventsTTL < MinEventsTTL || eventsTTL > MaxEventsTTL {
		errs = append(errs, fmt.Errorf("CACHE_EVENTS_TTL must be between %s and %s; got %s", MinEventsTTL, MaxEventsTTL, eventsTTL))
	} else {
		cfg.CacheEventsTTL = eventsTTL
	}

	// ANALYTICS_RETENTION_DAYS
	retStr := getString("ANALYTICS_RETENTION_DAYS", "90")
	retDays, err := strconv.Atoi(retStr)
	if err != nil || retDays < 1 {
		errs = append(errs, fmt.Errorf("ANALYTICS_RETENTION_DAYS must be an integer >= 1; got %q", retStr))
	} else {
		cfg.AnalyticsRetentionDays = retDays
	}

	// SEED_DEMO_DATA
	seedStr := getString("SEED_DEMO_DATA", "false")
	seedDemo, err := strconv.ParseBool(seedStr)
	if err != nil {
		errs = append(errs, fmt.Errorf("SEED_DEMO_DATA must be a boolean; got %q", seedStr))
	} else {
		cfg.SeedDemoData = seedDemo
	}
	if cfg.AppEnv == "production" && cfg.SeedDemoData {
		errs = append(errs, errors.New("SEED_DEMO_DATA cannot be enabled when APP_ENV=production"))
	}

	// RATE_LIMIT_RPS
	rpsStr := getString("RATE_LIMIT_RPS", "20")
	rps, err := strconv.ParseFloat(rpsStr, 64)
	if err != nil || rps <= 0 {
		errs = append(errs, fmt.Errorf("RATE_LIMIT_RPS must be > 0; got %q", rpsStr))
	} else {
		cfg.RateLimitRPS = rps
	}

	// RATE_LIMIT_BURST
	burstStr := getString("RATE_LIMIT_BURST", "40")
	burst, err := strconv.Atoi(burstStr)
	if err != nil || burst < 1 {
		errs = append(errs, fmt.Errorf("RATE_LIMIT_BURST must be an integer >= 1; got %q", burstStr))
	} else {
		cfg.RateLimitBurst = burst
	}

	// WEBHOOK_ALLOW_HTTP_DEV
	allowHTTPStr := getString("WEBHOOK_ALLOW_HTTP_DEV", "false")
	allowHTTP, err := strconv.ParseBool(allowHTTPStr)
	if err != nil {
		errs = append(errs, fmt.Errorf("WEBHOOK_ALLOW_HTTP_DEV must be a boolean; got %q", allowHTTPStr))
	} else {
		cfg.WebhookAllowHTTPDev = allowHTTP
	}
	if cfg.AppEnv == "production" && cfg.WebhookAllowHTTPDev {
		errs = append(errs, errors.New("WEBHOOK_ALLOW_HTTP_DEV cannot be enabled when APP_ENV=production"))
	}

	if len(errs) > 0 {
		return Config{}, errors.Join(errs...)
	}

	return cfg, nil
}

// LogValue implements slog.LogValuer to prevent leaking secrets into logs.
func (c Config) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String("app_env", c.AppEnv),
		slog.Int("app_port", c.AppPort),
		slog.String("log_level", c.LogLevel.String()),
		slog.String("database_url", "[REDACTED]"),
		slog.Int("admin_api_keys_count", len(c.AdminAPIKeys)),
		slog.String("google_provider_mode", string(c.GoogleProviderMode)),
		slog.Bool("google_credentials_configured", c.GoogleCredentialsPath != ""),
		slog.Duration("cache_metadata_ttl", c.CacheMetadataTTL),
		slog.Duration("cache_events_ttl", c.CacheEventsTTL),
		slog.Int("analytics_retention_days", c.AnalyticsRetentionDays),
		slog.Bool("seed_demo_data", c.SeedDemoData),
		slog.Float64("rate_limit_rps", c.RateLimitRPS),
		slog.Int("rate_limit_burst", c.RateLimitBurst),
		slog.Bool("webhook_allow_http_dev", c.WebhookAllowHTTPDev),
	)
}
