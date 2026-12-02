// Package config reads the API configuration from environment variables.
// Variables are documented in the repo-root .env.example.
package config

import (
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config is the process configuration. Fields that a milestone has not
// implemented yet are optional here; the owning package validates what it needs.
type Config struct {
	Port        string // PORT, default 8080
	DatabaseURL string // DATABASE_URL
	AppOrigin   string // APP_ORIGIN, public origin of the web app
	LogLevel    slog.Level

	// Google OAuth and secrets (M1 / M5).
	GoogleClientID     string // GOOGLE_CLIENT_ID
	GoogleClientSecret string // GOOGLE_CLIENT_SECRET
	OAuthRedirectURL   string // OAUTH_REDIRECT_URL
	SessionSecret      string // SESSION_SECRET
	UserHashSecret     string // USER_HASH_SECRET

	// ConsentPolicyVersion is the privacy policy version a consent PUT must name.
	ConsentPolicyVersion string // CONSENT_POLICY_VERSION, default v1

	// SchedulerTZ is the zone the in-process jobs bucket days in.
	SchedulerTZ string // SCHEDULER_TZ, default UTC

	// PartitionInterval is how often the partition lifecycle job runs.
	PartitionInterval time.Duration // PARTITION_JOB_INTERVAL, default 24h
	// PartitionAheadMonths is how many months beyond the current one get an
	// event_store partition.
	PartitionAheadMonths int // EVENT_STORE_PARTITION_AHEAD_MONTHS, default 2
	// EventRetentionMonths is how many months an event_store partition is kept
	// after its range ends; legal may change it.
	EventRetentionMonths int // EVENT_RETENTION_MONTHS, default 13

	// FunnelRollupHour and FunnelRollupMinute are the UTC start time of the
	// daily funnel-rollup job.
	FunnelRollupHour   int // FUNNEL_ROLLUP_HOUR_UTC, default 3
	FunnelRollupMinute int // FUNNEL_ROLLUP_MINUTE_UTC, default 0
	// FunnelRollupWindowDays is how many cohort days before the run day each
	// funnel-rollup run recomputes.
	FunnelRollupWindowDays int // FUNNEL_ROLLUP_WINDOW_DAYS, default 14

	// SegmentDailyHour and SegmentDailyMinute are the UTC time of day the
	// segment-daily job runs; it must start after the funnel rollup.
	SegmentDailyHour   int // SEGMENT_DAILY_AT (HH:MM, UTC), default 03:30
	SegmentDailyMinute int

	// RecHoldoutSalt salts the holdout bucket hash; the slate job refuses to
	// run without it. RecRefreshHour and RecRefreshMinute are its UTC start.
	RecHoldoutSalt   string // REC_HOLDOUT_SALT, no default
	RecRefreshHour   int    // REC_REFRESH_AT (HH:MM, UTC), default 04:00
	RecRefreshMinute int

	// InternalServiceToken is the bearer token of service-to-service routes
	// under /internal. Empty disables them: every request gets 401.
	InternalServiceToken string // INTERNAL_SERVICE_TOKEN, no default
	// RollupHealthEvery is how often the rollup health check runs.
	RollupHealthEvery time.Duration // ROLLUP_HEALTH_CHECK_INTERVAL, default 5m
	// RollupHealthExpected is how often each rollup job should succeed.
	RollupHealthExpected time.Duration // ROLLUP_HEALTH_EXPECTED_INTERVAL, default 24h
	// RollupHealthGrace is added to the expected interval before a job is stale.
	RollupHealthGrace time.Duration // ROLLUP_HEALTH_GRACE, default 24h
	// RollupHealthRunningTimeout is how long a running row may last before the
	// check marks it failed.
	RollupHealthRunningTimeout time.Duration // ROLLUP_HEALTH_RUNNING_TIMEOUT, default 1h

	// BundlePollFloor is the minimum gap between two bundle fetches per client.
	BundlePollFloor time.Duration // BUNDLE_POLL_FLOOR, default 1h
}

// Load reads Config from the environment.
func Load() (Config, error) {
	c := Config{
		Port:                 getenv("PORT", "8080"),
		DatabaseURL:          os.Getenv("DATABASE_URL"),
		AppOrigin:            getenv("APP_ORIGIN", "http://localhost:3000"),
		GoogleClientID:       os.Getenv("GOOGLE_CLIENT_ID"),
		GoogleClientSecret:   os.Getenv("GOOGLE_CLIENT_SECRET"),
		OAuthRedirectURL:     os.Getenv("OAUTH_REDIRECT_URL"),
		SessionSecret:        os.Getenv("SESSION_SECRET"),
		UserHashSecret:       os.Getenv("USER_HASH_SECRET"),
		ConsentPolicyVersion: getenv("CONSENT_POLICY_VERSION", "v1"),
		SchedulerTZ:          getenv("SCHEDULER_TZ", "UTC"),
		InternalServiceToken: os.Getenv("INTERNAL_SERVICE_TOKEN"),
	}
	c.BundlePollFloor = time.Hour
	if d, err := time.ParseDuration(getenv("BUNDLE_POLL_FLOOR", "1h")); err == nil && d > 0 {
		c.BundlePollFloor = d
	}
	c.PartitionInterval = 24 * time.Hour
	if d, err := time.ParseDuration(getenv("PARTITION_JOB_INTERVAL", "24h")); err == nil && d > 0 {
		c.PartitionInterval = d
	}
	c.PartitionAheadMonths = getenvInt("EVENT_STORE_PARTITION_AHEAD_MONTHS", 2, 1)
	c.EventRetentionMonths = getenvInt("EVENT_RETENTION_MONTHS", 13, 1)
	c.FunnelRollupHour = getenvInt("FUNNEL_ROLLUP_HOUR_UTC", 3, 0)
	if c.FunnelRollupHour > 23 {
		c.FunnelRollupHour = 3
	}
	c.FunnelRollupMinute = getenvInt("FUNNEL_ROLLUP_MINUTE_UTC", 0, 0)
	if c.FunnelRollupMinute > 59 {
		c.FunnelRollupMinute = 0
	}
	c.FunnelRollupWindowDays = getenvInt("FUNNEL_ROLLUP_WINDOW_DAYS", 14, 1)

	c.SegmentDailyHour, c.SegmentDailyMinute = 3, 30
	if v := getenv("SEGMENT_DAILY_AT", ""); v != "" {
		t, err := time.Parse("15:04", v)
		if err != nil {
			return Config{}, fmt.Errorf("SEGMENT_DAILY_AT: want HH:MM, got %q", v)
		}
		c.SegmentDailyHour, c.SegmentDailyMinute = t.Hour(), t.Minute()
	}
	c.RecHoldoutSalt = os.Getenv("REC_HOLDOUT_SALT")
	c.RecRefreshHour, c.RecRefreshMinute = 4, 0
	if v := getenv("REC_REFRESH_AT", ""); v != "" {
		t, err := time.Parse("15:04", v)
		if err != nil {
			return Config{}, fmt.Errorf("REC_REFRESH_AT: want HH:MM, got %q", v)
		}
		c.RecRefreshHour, c.RecRefreshMinute = t.Hour(), t.Minute()
	}
	c.RollupHealthEvery = getenvDuration("ROLLUP_HEALTH_CHECK_INTERVAL", 5*time.Minute)
	c.RollupHealthExpected = getenvDuration("ROLLUP_HEALTH_EXPECTED_INTERVAL", 24*time.Hour)
	c.RollupHealthGrace = getenvDuration("ROLLUP_HEALTH_GRACE", 24*time.Hour)
	c.RollupHealthRunningTimeout = getenvDuration("ROLLUP_HEALTH_RUNNING_TIMEOUT", time.Hour)
	if err := c.LogLevel.UnmarshalText([]byte(getenv("LOG_LEVEL", "info"))); err != nil {
		return Config{}, fmt.Errorf("LOG_LEVEL: %w", err)
	}
	return c, nil
}

func getenv(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

// getenvInt reads an integer of at least min, falling back to def when the
// variable is unset, malformed or too small.
func getenvInt(key string, def, min int) int {
	if n, err := strconv.Atoi(getenv(key, "")); err == nil && n >= min {
		return n
	}
	return def
}

// getenvDuration reads a positive duration, falling back to def when the
// variable is unset, malformed or not positive.
func getenvDuration(key string, def time.Duration) time.Duration {
	if d, err := time.ParseDuration(getenv(key, "")); err == nil && d > 0 {
		return d
	}
	return def
}
