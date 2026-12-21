// Package config reads the server's settings from environment variables
// (SPEC §8) and checks them.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Config is the server's complete configuration.
type Config struct {
	DatabaseURL            string
	ListenAddr             string
	PublicURL              *url.URL
	AutoMigrate            bool
	SessionTTL             time.Duration
	EmergencyWebhookURL    string
	EmergencyWebhookSecret string
	ReconcileInterval      time.Duration
	UsageRetentionDays     int
	LogLevel               slog.Level
	OTLPEndpoint           string
	MetricsEnabled         bool
}

// Load reads every setting through getenv and reports all problems at once.
func Load(getenv func(string) string) (Config, error) {
	r := reader{getenv: getenv}
	c := Config{
		DatabaseURL:            r.required("DATABASE_URL"),
		ListenAddr:             r.str("LISTEN_ADDR", ":8080"),
		PublicURL:              r.publicURL("PUBLIC_URL"),
		AutoMigrate:            r.boolean("AUTO_MIGRATE", true),
		SessionTTL:             r.duration("SESSION_TTL", 168*time.Hour),
		EmergencyWebhookURL:    r.str("EMERGENCY_WEBHOOK_URL", ""),
		EmergencyWebhookSecret: r.str("EMERGENCY_WEBHOOK_SECRET", ""),
		ReconcileInterval:      r.duration("RECONCILE_INTERVAL", 30*time.Second),
		UsageRetentionDays:     r.positiveInt("USAGE_RETENTION_DAYS", 90),
		LogLevel:               r.logLevel("LOG_LEVEL", slog.LevelInfo),
		OTLPEndpoint:           r.str("OTEL_EXPORTER_OTLP_ENDPOINT", ""),
		MetricsEnabled:         r.boolean("METRICS_ENABLED", true),
	}
	if c.EmergencyWebhookURL != "" && c.EmergencyWebhookSecret == "" {
		r.fail("EMERGENCY_WEBHOOK_SECRET", "is required when EMERGENCY_WEBHOOK_URL is set")
	}
	if len(r.errs) > 0 {
		return Config{}, errors.Join(r.errs...)
	}
	return c, nil
}

type reader struct {
	getenv func(string) string
	errs   []error
}

func (r *reader) fail(name, problem string) {
	r.errs = append(r.errs, fmt.Errorf("%s %s", name, problem))
}

func (r *reader) str(name, def string) string {
	if v := strings.TrimSpace(r.getenv(name)); v != "" {
		return v
	}
	return def
}

func (r *reader) required(name string) string {
	v := strings.TrimSpace(r.getenv(name))
	if v == "" {
		r.fail(name, "is required")
	}
	return v
}

func (r *reader) publicURL(name string) *url.URL {
	v := r.required(name)
	if v == "" {
		return nil
	}
	u, err := url.Parse(v)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		r.fail(name, fmt.Sprintf("must be an absolute http or https URL, got %q", v))
		return nil
	}
	return u
}

func (r *reader) boolean(name string, def bool) bool {
	v := strings.TrimSpace(r.getenv(name))
	if v == "" {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		r.fail(name, fmt.Sprintf("must be true or false, got %q", v))
	}
	return b
}

func (r *reader) duration(name string, def time.Duration) time.Duration {
	v := strings.TrimSpace(r.getenv(name))
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		r.fail(name, fmt.Sprintf("must be a positive duration such as 30s or 168h, got %q", v))
	}
	return d
}

func (r *reader) positiveInt(name string, def int) int {
	v := strings.TrimSpace(r.getenv(name))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		r.fail(name, fmt.Sprintf("must be a positive whole number, got %q", v))
	}
	return n
}

func (r *reader) logLevel(name string, def slog.Level) slog.Level {
	v := strings.TrimSpace(r.getenv(name))
	if v == "" {
		return def
	}
	var l slog.Level
	if err := l.UnmarshalText([]byte(v)); err != nil {
		r.fail(name, fmt.Sprintf("must be debug, info, warn or error, got %q", v))
	}
	return l
}
