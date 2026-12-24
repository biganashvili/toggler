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
	PasswordLinkTTL        time.Duration
	EmergencyWebhookURL    string
	EmergencyWebhookSecret string
	ReconcileInterval      time.Duration
	SSEHeartbeatInterval   time.Duration
	UsageRetentionDays     int
	ChangeRequestTTL       time.Duration // how long a change request waits for review
	ChangeRequestSweep     time.Duration // how often pending requests past their expiry are expired
	LogLevel               slog.Level
	OTLPEndpoint           string
	MetricsEnabled         bool
}

// Load reads every setting through getenv and reports all problems at once.
func Load(getenv func(string) string) (Config, error) {
	r := reader{getenv: getenv}
	c := Config{
		DatabaseURL:            r.required("DATABASE_URL"),
		ListenAddr:             r.optional("LISTEN_ADDR", ":8080"),
		PublicURL:              r.publicURL("PUBLIC_URL"),
		AutoMigrate:            r.boolean("AUTO_MIGRATE", true),
		SessionTTL:             r.duration("SESSION_TTL", 168*time.Hour),
		PasswordLinkTTL:        r.duration("PASSWORD_LINK_TTL", 72*time.Hour),
		EmergencyWebhookURL:    r.optional("EMERGENCY_WEBHOOK_URL", ""),
		EmergencyWebhookSecret: r.optional("EMERGENCY_WEBHOOK_SECRET", ""),
		ReconcileInterval:      r.duration("RECONCILE_INTERVAL", 30*time.Second),
		SSEHeartbeatInterval:   r.duration("SSE_HEARTBEAT_INTERVAL", 25*time.Second),
		UsageRetentionDays:     r.positiveInt("USAGE_RETENTION_DAYS", 90),
		ChangeRequestTTL:       r.duration("CHANGE_REQUEST_TTL", 14*24*time.Hour),
		ChangeRequestSweep:     r.duration("CHANGE_REQUEST_EXPIRY_INTERVAL", time.Minute),
		LogLevel:               r.logLevel("LOG_LEVEL", slog.LevelInfo),
		OTLPEndpoint:           r.optionalURL("OTEL_EXPORTER_OTLP_ENDPOINT"),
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

// SecureCookies reports whether session cookies get the Secure flag: yes for
// an https PUBLIC_URL, and for http on localhost, which browsers treat as
// secure. On any other plain-http address a Secure cookie would never be sent
// back, so login could not work.
func (c Config) SecureCookies() bool {
	if c.PublicURL.Scheme == "https" {
		return true
	}
	switch c.PublicURL.Hostname() {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	return false
}

type reader struct {
	getenv func(string) string
	errs   []error
}

func (r *reader) fail(name, problem string) {
	r.errs = append(r.errs, fmt.Errorf("%s %s", name, problem))
}

// lookup returns the trimmed value of name, and whether it is set.
func (r *reader) lookup(name string) (string, bool) {
	v := strings.TrimSpace(r.getenv(name))
	return v, v != ""
}

func (r *reader) optional(name, def string) string {
	if v, ok := r.lookup(name); ok {
		return v
	}
	return def
}

func (r *reader) required(name string) string {
	v, ok := r.lookup(name)
	if !ok {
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

// optionalURL is an absolute http or https URL, or "" when unset.
func (r *reader) optionalURL(name string) string {
	v, ok := r.lookup(name)
	if !ok {
		return ""
	}
	if u, err := url.Parse(v); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		r.fail(name, fmt.Sprintf("must be an absolute http or https URL, got %q", v))
		return ""
	}
	return v
}

func (r *reader) boolean(name string, def bool) bool {
	v, ok := r.lookup(name)
	if !ok {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		r.fail(name, fmt.Sprintf("must be true or false, got %q", v))
	}
	return b
}

func (r *reader) duration(name string, def time.Duration) time.Duration {
	v, ok := r.lookup(name)
	if !ok {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		r.fail(name, fmt.Sprintf("must be a positive duration such as 30s or 168h, got %q", v))
	}
	return d
}

func (r *reader) positiveInt(name string, def int) int {
	v, ok := r.lookup(name)
	if !ok {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		r.fail(name, fmt.Sprintf("must be a positive whole number, got %q", v))
	}
	return n
}

func (r *reader) logLevel(name string, def slog.Level) slog.Level {
	v, ok := r.lookup(name)
	if !ok {
		return def
	}
	switch strings.ToLower(v) {
	case "debug":
		return slog.LevelDebug
	case "info":
		return slog.LevelInfo
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	}
	r.fail(name, fmt.Sprintf("must be debug, info, warn or error, got %q", v))
	return def
}
