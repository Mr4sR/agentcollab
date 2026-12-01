package config

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestLoadAppliesDefaults(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("AC_DATA_DIR", dir)
	t.Setenv("AC_PUBLIC_URL", "")
	for _, k := range []string{"AC_DATABASE_URL", "AC_REDIS_URL", "AC_HTTP_ADDR", "AC_SESSION_TTL", "AC_CORS_ORIGINS"} {
		t.Setenv(k, "")
	}
	cfg, err := Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if cfg.HTTPAddr != ":8080" {
		t.Fatalf("default addr: %s", cfg.HTTPAddr)
	}
	if cfg.PublicURL != "http://localhost:8080" {
		t.Fatalf("default public url: %s", cfg.PublicURL)
	}
	if cfg.SessionTTL != 12*time.Hour {
		t.Fatalf("default session ttl: %v", cfg.SessionTTL)
	}
	if len(cfg.CORSOrigins) != 1 || cfg.CORSOrigins[0] != "http://localhost:5173" {
		t.Fatalf("cors defaults: %v", cfg.CORSOrigins)
	}
	if cfg.SecureCookies {
		t.Fatal("secure cookies must be off by default for local development")
	}
}

func TestOverlayRoundTrip(t *testing.T) {
	dir := t.TempDir()
	want := Overlay{DatabaseURL: "postgres://u:p@h:5432/db?sslmode=disable", RedisURL: "redis://h:6379/2"}
	if err := WriteOverlay(dir, want); err != nil {
		t.Fatalf("write: %v", err)
	}
	got, err := ReadOverlay(dir)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if got != want {
		t.Fatalf("round trip mismatch: %+v != %+v", got, want)
	}
	info, err := os.Stat(OverlayPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	// Windows reports synthetic permissions, so the 0600 guarantee is only
	// assertable on platforms with POSIX modes.
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		t.Fatalf("overlay must not be group/world readable, got %v", info.Mode().Perm())
	}
	if _, err := os.Stat(filepath.Join(dir, "config.json.tmp")); !os.IsNotExist(err) {
		t.Fatal("temporary overlay file must be renamed, not left behind")
	}
}

func TestEnvOverridesOverlay(t *testing.T) {
	dir := t.TempDir()
	if err := WriteOverlay(dir, Overlay{DatabaseURL: "postgres://from-overlay/db", RedisURL: "redis://overlay"}); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AC_DATA_DIR", dir)
	t.Setenv("AC_DATABASE_URL", "postgres://from-env/db")
	t.Setenv("AC_REDIS_URL", "")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.DatabaseURL != "postgres://from-env/db" {
		t.Fatalf("environment must win: %s", cfg.DatabaseURL)
	}
	if cfg.RedisURL != "redis://overlay" {
		t.Fatalf("overlay must fill an unset redis url: %s", cfg.RedisURL)
	}
}

func TestCORSOriginsDropTrailingSlash(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("AC_DATA_DIR", dir)
	t.Setenv("AC_CORS_ORIGINS", "https://app.example.com/, https://two.example.com ,")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"https://app.example.com", "https://two.example.com"}
	if len(cfg.CORSOrigins) != len(want) {
		t.Fatalf("got %v want %v", cfg.CORSOrigins, want)
	}
	for i, w := range want {
		if cfg.CORSOrigins[i] != w {
			t.Fatalf("origin %d = %q want %q", i, cfg.CORSOrigins[i], w)
		}
	}
}

func TestReadOverlayToleratesMissingFile(t *testing.T) {
	ov, err := ReadOverlay(t.TempDir())
	if err != nil || ov.DatabaseURL != "" {
		t.Fatalf("missing file must be fine: %v %+v", err, ov)
	}
}