package config

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func mapLookup(env map[string]string) func(string) (string, bool) {
	return func(key string) (string, bool) {
		v, ok := env[key]
		return v, ok
	}
}

func baseValidEnv() map[string]string {
	return map[string]string{
		"DATABASE_URL":   "postgres://campus:secret_pass@localhost:5433/campus_room_status?sslmode=disable",
		"ADMIN_API_KEYS": "super-secret-key-1, super-secret-key-2",
	}
}

func TestLoadFromLookup_Defaults(t *testing.T) {
	cfg, err := LoadFromLookup(mapLookup(baseValidEnv()))
	if err != nil {
		t.Fatalf("expected valid config, got error: %v", err)
	}

	if cfg.AppEnv != "development" {
		t.Errorf("AppEnv = %q, want development", cfg.AppEnv)
	}
	if cfg.AppPort != 8080 {
		t.Errorf("AppPort = %d, want 8080", cfg.AppPort)
	}
	if cfg.LogLevel != slog.LevelInfo {
		t.Errorf("LogLevel = %v, want info", cfg.LogLevel)
	}
	if len(cfg.AdminAPIKeys) != 2 || cfg.AdminAPIKeys[0] != "super-secret-key-1" || cfg.AdminAPIKeys[1] != "super-secret-key-2" {
		t.Errorf("AdminAPIKeys = %#v, want 2 trimmed keys", cfg.AdminAPIKeys)
	}
	if cfg.GoogleProviderMode != ProviderModeFake {
		t.Errorf("GoogleProviderMode = %q, want fake", cfg.GoogleProviderMode)
	}
	if cfg.CacheMetadataTTL != 60*time.Minute {
		t.Errorf("CacheMetadataTTL = %s, want 1h0m0s", cfg.CacheMetadataTTL)
	}
	if cfg.CacheEventsTTL != 2*time.Minute {
		t.Errorf("CacheEventsTTL = %s, want 2m0s", cfg.CacheEventsTTL)
	}
	if cfg.AnalyticsRetentionDays != 90 {
		t.Errorf("AnalyticsRetentionDays = %d, want 90", cfg.AnalyticsRetentionDays)
	}
	if cfg.SeedDemoData {
		t.Error("SeedDemoData = true, want false")
	}
	if cfg.RateLimitRPS != 20 || cfg.RateLimitBurst != 40 {
		t.Errorf("RateLimit = (%v, %d), want (20, 40)", cfg.RateLimitRPS, cfg.RateLimitBurst)
	}
}

func TestLoadFromLookup_ValidationErrors(t *testing.T) {
	tests := []struct {
		name        string
		mutate      func(map[string]string)
		wantErrPart string
	}{
		{
			name:        "missing DATABASE_URL",
			mutate:      func(m map[string]string) { delete(m, "DATABASE_URL") },
			wantErrPart: "DATABASE_URL is required",
		},
		{
			name:        "missing ADMIN_API_KEYS",
			mutate:      func(m map[string]string) { delete(m, "ADMIN_API_KEYS") },
			wantErrPart: "ADMIN_API_KEYS is required",
		},
		{
			name:        "metadata TTL below 1h",
			mutate:      func(m map[string]string) { m["CACHE_METADATA_TTL"] = "30m" },
			wantErrPart: "CACHE_METADATA_TTL must be at least",
		},
		{
			name:        "events TTL below 1m",
			mutate:      func(m map[string]string) { m["CACHE_EVENTS_TTL"] = "30s" },
			wantErrPart: "CACHE_EVENTS_TTL must be between",
		},
		{
			name:        "events TTL above 5m",
			mutate:      func(m map[string]string) { m["CACHE_EVENTS_TTL"] = "10m" },
			wantErrPart: "CACHE_EVENTS_TTL must be between",
		},
		{
			name:        "invalid provider mode",
			mutate:      func(m map[string]string) { m["GOOGLE_PROVIDER_MODE"] = "mock" },
			wantErrPart: "GOOGLE_PROVIDER_MODE must be one of",
		},
		{
			name:        "google mode without credentials path",
			mutate:      func(m map[string]string) { m["GOOGLE_PROVIDER_MODE"] = "google" },
			wantErrPart: "GOOGLE_APPLICATION_CREDENTIALS is required",
		},
		{
			name:        "hybrid mode without credentials path",
			mutate:      func(m map[string]string) { m["GOOGLE_PROVIDER_MODE"] = "hybrid" },
			wantErrPart: "GOOGLE_APPLICATION_CREDENTIALS is required",
		},
		{
			name:        "invalid port",
			mutate:      func(m map[string]string) { m["APP_PORT"] = "70000" },
			wantErrPart: "APP_PORT must be an integer",
		},
		{
			name: "seed demo forbidden in production",
			mutate: func(m map[string]string) {
				m["APP_ENV"] = "production"
				m["SEED_DEMO_DATA"] = "true"
			},
			wantErrPart: "SEED_DEMO_DATA cannot be enabled when APP_ENV=production",
		},
		{
			name: "http webhook forbidden in production",
			mutate: func(m map[string]string) {
				m["APP_ENV"] = "production"
				m["WEBHOOK_ALLOW_HTTP_DEV"] = "true"
			},
			wantErrPart: "WEBHOOK_ALLOW_HTTP_DEV cannot be enabled when APP_ENV=production",
		},
		{
			name:        "invalid GOOGLE_HYBRID_CALENDARS entry",
			mutate:      func(m map[string]string) { m["GOOGLE_HYBRID_CALENDARS"] = "AMPHI-A-no-equals" },
			wantErrPart: "GOOGLE_HYBRID_CALENDARS invalid entry",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := baseValidEnv()
			tc.mutate(env)
			_, err := LoadFromLookup(mapLookup(env))
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantErrPart)
			}
			if !strings.Contains(err.Error(), tc.wantErrPart) {
				t.Fatalf("error %q does not contain %q", err.Error(), tc.wantErrPart)
			}
		})
	}
}

func TestConfig_LogValueRedactsSecrets(t *testing.T) {
	cfg, err := LoadFromLookup(mapLookup(baseValidEnv()))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	logger.Info("startup config", "config", cfg)

	logged := buf.String()
	for _, secret := range []string{"secret_pass", "super-secret-key-1", "super-secret-key-2"} {
		if strings.Contains(logged, secret) {
			t.Errorf("logged config leaked secret %q: %s", secret, logged)
		}
	}
	if !strings.Contains(logged, "[REDACTED]") {
		t.Errorf("expected [REDACTED] marker in log output: %s", logged)
	}
}
