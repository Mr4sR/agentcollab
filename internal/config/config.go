// Package config loads AgentCollab configuration from environment variables
// with an optional JSON overlay file written by the installation wizard.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Config is the full runtime configuration of the server. Secrets live only in
// environment variables or the overlay file; they are never returned by the API.
type Config struct {
	DataDir        string
	HTTPAddr       string
	PublicURL      string
	DatabaseURL    string
	RedisURL       string
	CORSOrigins    []string
	LogLevel       string
	SessionTTL     time.Duration
	RememberTTL    time.Duration
	SecureCookies  bool
	DefaultLockTTL time.Duration
	MaxBodyBytes   int64
	AutoSetup      bool
	AutoAdminEmail string
	AutoAdminUser  string
	AutoAdminPass  string
	AutoAdminName  string
	AutoOrgName    string
	AutoOrgSlug    string
}

// Overlay is the subset of configuration the setup wizard may persist. It is
// stored outside the database because the database is what it configures.
type Overlay struct {
	DatabaseURL string `json:"database_url,omitempty"`
	RedisURL    string `json:"redis_url,omitempty"`
}

// OverlayPath returns the location of the wizard-written overlay file.
func OverlayPath(dataDir string) string { return filepath.Join(dataDir, "config.json") }

// Load reads environment configuration and applies the overlay when present.
// Environment variables always win over the overlay file.
func Load() (Config, error) {
	c := Config{
		DataDir:        env("AC_DATA_DIR", "./data"),
		HTTPAddr:       env("AC_HTTP_ADDR", ":8080"),
		PublicURL:      strings.TrimRight(env("AC_PUBLIC_URL", "http://localhost:8080"), "/"),
		DatabaseURL:    os.Getenv("AC_DATABASE_URL"),
		RedisURL:       env("AC_REDIS_URL", "redis://127.0.0.1:6379/0"),
		CORSOrigins:    splitList(env("AC_CORS_ORIGINS", "http://localhost:5173")),
		LogLevel:       env("AC_LOG_LEVEL", "info"),
		SessionTTL:     envDur("AC_SESSION_TTL", 12*time.Hour),
		RememberTTL:    envDur("AC_REMEMBER_TTL", 30*24*time.Hour),
		SecureCookies:  envBool("AC_SECURE_COOKIES", false),
		DefaultLockTTL: envDur("AC_DEFAULT_LOCK_TTL", 5*time.Minute),
		MaxBodyBytes:   envInt("AC_MAX_BODY_BYTES", 1<<20),
		AutoSetup:      envBool("AC_SETUP_AUTO", false),
		AutoAdminEmail: os.Getenv("AC_SETUP_ADMIN_EMAIL"),
		AutoAdminUser:  os.Getenv("AC_SETUP_ADMIN_USERNAME"),
		AutoAdminPass:  os.Getenv("AC_SETUP_ADMIN_PASSWORD"),
		AutoAdminName:  env("AC_SETUP_ADMIN_NAME", "Administrator"),
		AutoOrgName:    env("AC_SETUP_ORG_NAME", "AgentCollab"),
		AutoOrgSlug:    env("AC_SETUP_ORG_SLUG", "agentcollab"),
	}
	if err := os.MkdirAll(c.DataDir, 0o750); err != nil {
		return c, fmt.Errorf("create data dir: %w", err)
	}
	ov, err := ReadOverlay(c.DataDir)
	if err != nil {
		return c, err
	}
	if c.DatabaseURL == "" {
		c.DatabaseURL = ov.DatabaseURL
	}
	if os.Getenv("AC_REDIS_URL") == "" && ov.RedisURL != "" {
		c.RedisURL = ov.RedisURL
	}
	if c.PublicURL == "" {
		return c, errors.New("AC_PUBLIC_URL must not be empty")
	}
	return c, nil
}

// ReadOverlay loads the config overlay, tolerating a missing file.
func ReadOverlay(dataDir string) (Overlay, error) {
	var ov Overlay
	b, err := os.ReadFile(OverlayPath(dataDir))
	if errors.Is(err, os.ErrNotExist) {
		return ov, nil
	}
	if err != nil {
		return ov, fmt.Errorf("read config overlay: %w", err)
	}
	if err := json.Unmarshal(b, &ov); err != nil {
		return ov, fmt.Errorf("parse config overlay: %w", err)
	}
	return ov, nil
}

// WriteOverlay persists connection settings atomically with 0600 permissions.
func WriteOverlay(dataDir string, ov Overlay) error {
	if err := os.MkdirAll(dataDir, 0o750); err != nil {
		return err
	}
	b, err := json.MarshalIndent(ov, "", "  ")
	if err != nil {
		return err
	}
	tmp := OverlayPath(dataDir) + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, OverlayPath(dataDir))
}

func env(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func envBool(k string, def bool) bool {
	v := strings.TrimSpace(os.Getenv(k))
	if v == "" {
		return def
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return def
	}
	return b
}

func envInt(k string, def int64) int64 {
	v := strings.TrimSpace(os.Getenv(k))
	if v == "" {
		return def
	}
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return def
	}
	return n
}

func envDur(k string, def time.Duration) time.Duration {
	v := strings.TrimSpace(os.Getenv(k))
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return def
	}
	return d
}

// splitList parses a comma-separated list of origins. A trailing slash is
// stripped because browsers send Origin without one, so "https://app/" would
// otherwise silently never match.
func splitList(s string) []string {
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimRight(strings.TrimSpace(p), "/")
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}
