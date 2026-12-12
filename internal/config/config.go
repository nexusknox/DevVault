// Package config loads application configuration from environment variables.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Environment names.
const (
	EnvDevelopment = "development"
	EnvProduction  = "production"
)

// Config holds all runtime configuration. It is built once at startup and
// passed explicitly to the components that need it.
type Config struct {
	App       AppConfig
	DB        DBConfig
	Session   SessionConfig
	Org       OrgConfig
	SMTP      SMTPConfig
	Storage   StorageConfig
	Repo      RepoConfig
	WebSocket WebSocketConfig
}

type AppConfig struct {
	Env       string
	Port      int
	BaseURL   string
	SecretKey string
	LogLevel  slog.Level
}

type DBConfig struct {
	Host         string
	Port         int
	User         string
	Password     string
	Name         string
	SSLMode      string
	MaxOpenConns int
	MaxIdleConns int
}

type SessionConfig struct {
	CookieName      string
	Duration        time.Duration
	CleanupInterval time.Duration
}

type OrgConfig struct {
	// InvitationTTL is how long an organization invitation stays valid.
	InvitationTTL time.Duration
}

type SMTPConfig struct {
	Host     string
	Port     int
	Username string
	Password string
	From     string
}

type StorageConfig struct {
	Root          string
	MaxUploadSize int64
}

// RepoConfig limits repository file uploads.
type RepoConfig struct {
	// MaxFileSize is the largest file that can be uploaded to a
	// repository. It cannot exceed StorageConfig.MaxUploadSize, which
	// bounds the whole upload request.
	MaxFileSize int64
	// MaxFilesPerUpload is how many files one upload may contain.
	MaxFilesPerUpload int
}

type WebSocketConfig struct {
	// AllowedOrigins lists Origin header values accepted for WebSocket
	// upgrades. It defaults to the origin of APP_BASE_URL.
	AllowedOrigins []string
}

// Enabled reports whether SMTP delivery is configured. Without it, emails
// are written to the log instead.
func (c SMTPConfig) Enabled() bool { return c.Host != "" }

// IsProduction reports whether the app runs in production mode.
func (c AppConfig) IsProduction() bool { return c.Env == EnvProduction }

// Addr returns the listen address for the HTTP server.
func (c AppConfig) Addr() string { return fmt.Sprintf(":%d", c.Port) }

// DSN returns a PostgreSQL connection string in URL form.
func (c DBConfig) DSN() string {
	u := url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(c.User, c.Password),
		Host:   fmt.Sprintf("%s:%d", c.Host, c.Port),
		Path:   "/" + c.Name,
	}
	q := u.Query()
	q.Set("sslmode", c.SSLMode)
	u.RawQuery = q.Encode()
	return u.String()
}

// Load reads configuration from the process environment.
func Load() (*Config, error) {
	return LoadFrom(os.LookupEnv)
}

// LookupFunc matches os.LookupEnv so tests can supply their own environment.
type LookupFunc func(key string) (string, bool)

// LoadFrom reads configuration using the given lookup function. All problems
// are collected and returned together so a misconfigured deployment fails
// with one clear message.
func LoadFrom(lookup LookupFunc) (*Config, error) {
	r := reader{lookup: lookup}

	cfg := &Config{
		App: AppConfig{
			Env:       r.str("APP_ENV", EnvDevelopment),
			Port:      r.integer("APP_PORT", 8080),
			BaseURL:   r.str("APP_BASE_URL", "http://localhost:8080"),
			SecretKey: r.required("APP_SECRET_KEY"),
			LogLevel:  r.logLevel("LOG_LEVEL", slog.LevelInfo),
		},
		DB: DBConfig{
			Host:         r.required("DB_HOST"),
			Port:         r.integer("DB_PORT", 5432),
			User:         r.required("DB_USER"),
			Password:     r.str("DB_PASSWORD", ""),
			Name:         r.required("DB_NAME"),
			SSLMode:      r.str("DB_SSLMODE", "disable"),
			MaxOpenConns: r.integer("DB_MAX_OPEN_CONNS", 25),
			MaxIdleConns: r.integer("DB_MAX_IDLE_CONNS", 5),
		},
		Session: SessionConfig{
			CookieName:      r.str("SESSION_COOKIE_NAME", "devvault_session"),
			Duration:        r.duration("SESSION_DURATION", 24*time.Hour),
			CleanupInterval: r.duration("SESSION_CLEANUP_INTERVAL", time.Hour),
		},
		Org: OrgConfig{
			InvitationTTL: r.duration("INVITATION_TTL", 7*24*time.Hour),
		},
		SMTP: SMTPConfig{
			Host:     r.str("SMTP_HOST", ""),
			Port:     r.integer("SMTP_PORT", 587),
			Username: r.str("SMTP_USERNAME", ""),
			Password: r.str("SMTP_PASSWORD", ""),
			From:     r.str("SMTP_FROM", ""),
		},
		Storage: StorageConfig{
			Root:          r.str("STORAGE_ROOT", "./storage"),
			MaxUploadSize: int64(r.integer("MAX_UPLOAD_SIZE", 10<<20)),
		},
		Repo: RepoConfig{
			MaxFileSize:       int64(r.integer("REPO_MAX_FILE_SIZE", 5<<20)),
			MaxFilesPerUpload: r.integer("REPO_MAX_FILES_PER_UPLOAD", 20),
		},
		WebSocket: WebSocketConfig{
			AllowedOrigins: r.list("WEBSOCKET_ALLOWED_ORIGINS"),
		},
	}
	if len(cfg.WebSocket.AllowedOrigins) == 0 {
		if u, err := url.Parse(cfg.App.BaseURL); err == nil && u.Host != "" {
			cfg.WebSocket.AllowedOrigins = []string{u.Scheme + "://" + u.Host}
		}
	}

	cfg.validate(&r)
	if len(r.errs) > 0 {
		return nil, fmt.Errorf("invalid configuration:\n  - %s", strings.Join(r.errs, "\n  - "))
	}
	return cfg, nil
}

func (c *Config) validate(r *reader) {
	switch c.App.Env {
	case EnvDevelopment, EnvProduction:
	default:
		r.fail("APP_ENV must be %q or %q, got %q", EnvDevelopment, EnvProduction, c.App.Env)
	}
	if c.App.SecretKey != "" && len(c.App.SecretKey) < 32 {
		r.fail("APP_SECRET_KEY must be at least 32 characters")
	}
	if c.App.Port < 1 || c.App.Port > 65535 {
		r.fail("APP_PORT must be between 1 and 65535")
	}
	if u, err := url.Parse(c.App.BaseURL); err != nil || u.Scheme == "" || u.Host == "" {
		r.fail("APP_BASE_URL must be an absolute URL such as https://devvault.example.com")
	}
	if c.App.IsProduction() && c.DB.SSLMode == "disable" {
		slog.Warn("DB_SSLMODE=disable in production; use it only when PostgreSQL is reachable over localhost or a private network")
	}
	if c.Session.Duration < time.Minute {
		r.fail("SESSION_DURATION must be at least 1m")
	}
	if c.Session.CleanupInterval < time.Minute {
		r.fail("SESSION_CLEANUP_INTERVAL must be at least 1m")
	}
	if c.Session.CookieName == "" {
		r.fail("SESSION_COOKIE_NAME must not be empty")
	}
	if c.Org.InvitationTTL < time.Hour || c.Org.InvitationTTL > 30*24*time.Hour {
		r.fail("INVITATION_TTL must be between 1h and 720h")
	}
	if c.SMTP.Enabled() {
		if c.SMTP.From == "" {
			r.fail("SMTP_FROM is required when SMTP_HOST is set")
		}
		if c.SMTP.Port < 1 || c.SMTP.Port > 65535 {
			r.fail("SMTP_PORT must be between 1 and 65535")
		}
	}
	if c.Storage.MaxUploadSize <= 0 {
		r.fail("MAX_UPLOAD_SIZE must be positive")
	}
	if c.Storage.Root == "" {
		r.fail("STORAGE_ROOT must not be empty")
	}
	if c.Repo.MaxFileSize <= 0 || c.Repo.MaxFileSize > c.Storage.MaxUploadSize {
		r.fail("REPO_MAX_FILE_SIZE must be positive and at most MAX_UPLOAD_SIZE (%d)", c.Storage.MaxUploadSize)
	}
	if c.Repo.MaxFilesPerUpload < 1 || c.Repo.MaxFilesPerUpload > 100 {
		r.fail("REPO_MAX_FILES_PER_UPLOAD must be between 1 and 100")
	}
	for _, o := range c.WebSocket.AllowedOrigins {
		if u, err := url.Parse(o); err != nil || u.Scheme == "" || u.Host == "" || u.Path != "" {
			r.fail("WEBSOCKET_ALLOWED_ORIGINS entry %q must be an origin such as https://devvault.example.com", o)
		}
	}
}

// reader wraps a lookup function and accumulates errors.
type reader struct {
	lookup LookupFunc
	errs   []string
}

func (r *reader) fail(format string, args ...any) {
	r.errs = append(r.errs, fmt.Sprintf(format, args...))
}

func (r *reader) raw(key string) (string, bool) {
	v, ok := r.lookup(key)
	v = strings.TrimSpace(v)
	return v, ok && v != ""
}

func (r *reader) str(key, def string) string {
	if v, ok := r.raw(key); ok {
		return v
	}
	return def
}

func (r *reader) required(key string) string {
	v, ok := r.raw(key)
	if !ok {
		r.fail("%s is required", key)
	}
	return v
}

func (r *reader) integer(key string, def int) int {
	v, ok := r.raw(key)
	if !ok {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		r.fail("%s must be an integer, got %q", key, v)
		return def
	}
	return n
}

func (r *reader) duration(key string, def time.Duration) time.Duration {
	v, ok := r.raw(key)
	if !ok {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		r.fail("%s must be a duration such as 30m or 24h, got %q", key, v)
		return def
	}
	return d
}

func (r *reader) list(key string) []string {
	v, ok := r.raw(key)
	if !ok {
		return nil
	}
	var out []string
	for _, part := range strings.Split(v, ",") {
		if part = strings.TrimSpace(part); part != "" {
			out = append(out, part)
		}
	}
	return out
}

func (r *reader) logLevel(key string, def slog.Level) slog.Level {
	v, ok := r.raw(key)
	if !ok {
		return def
	}
	var lvl slog.Level
	if err := lvl.UnmarshalText([]byte(v)); err != nil {
		r.fail("%s must be one of debug, info, warn, error, got %q", key, v)
		return def
	}
	return lvl
}

// ErrNoEnvFile is returned by LoadDotEnv when the file does not exist.
var ErrNoEnvFile = errors.New("env file not found")
