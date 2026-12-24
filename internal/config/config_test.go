package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoadFromLookupDefaults(t *testing.T) {
	cfg, err := LoadFromLookup(func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.Host != DefaultHost || cfg.Port != DefaultPort || cfg.DatabasePath != DefaultDatabasePath {
		t.Fatalf("unexpected basic defaults: %+v", cfg)
	}
	if cfg.FetchIntervalSeconds != nil {
		t.Fatalf("expected nil FetchIntervalSeconds when unset, got %d", *cfg.FetchIntervalSeconds)
	}
	if cfg.EffectiveFetchIntervalSeconds() != 1800 {
		t.Fatalf("expected effective interval 1800, got %d", cfg.EffectiveFetchIntervalSeconds())
	}
	if cfg.CheckInterval != time.Minute {
		t.Fatalf("expected check interval 1m, got %v", cfg.CheckInterval)
	}
	if cfg.Workers != 4 {
		t.Fatalf("expected 4 workers, got %d", cfg.Workers)
	}
	if cfg.IsConfigured() {
		t.Fatalf("expected IsConfigured=false when secrets missing")
	}
	if cfg.ListenAddr() != "127.0.0.1:8000" {
		t.Fatalf("unexpected listen addr: %s", cfg.ListenAddr())
	}
}

func TestLoadDotEnvAndEnvPrecedence(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")
	content := `
# comment line
HOST=0.0.0.0
PORT=9090 # inline comment
export DATABASE_PATH='/data/pushrss.db'
PUSHRSS_MASTER_KEY="MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="
PUSHRSS_ADMIN_PASSWORD="file-password"
PUSHRSS_FETCH_INTERVAL_MINUTES=15
PUSHRSS_CHECK_INTERVAL_MINUTES=2
PUSHRSS_WEB_DIR=./web/dist
PUSHRSS_WORKERS=8
`
	if err := os.WriteFile(envPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	// Process env must win over .env file.
	t.Setenv("PORT", "7001")
	t.Setenv("PUSHRSS_ADMIN_PASSWORD", "env-password")
	t.Setenv("PUSHRSS_WORKERS", "")

	// Ensure other keys are unset in process env for this test.
	for _, k := range []string{
		"HOST", "DATABASE_PATH", "PUSHRSS_MASTER_KEY", "PUSHRSS_ADMIN_TOKEN",
		"PUSHRSS_FETCH_INTERVAL_MINUTES", "PUSHRSS_CHECK_INTERVAL_MINUTES", "PUSHRSS_WEB_DIR",
	} {
		if orig, ok := os.LookupEnv(k); ok {
			t.Cleanup(func() { _ = os.Setenv(k, orig) })
			_ = os.Unsetenv(k)
		}
	}

	cfg, err := Load(envPath)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.Host != "0.0.0.0" {
		t.Fatalf("expected HOST 0.0.0.0, got %q", cfg.Host)
	}
	if cfg.Port != 7001 {
		t.Fatalf("expected PORT 7001 from process env, got %d", cfg.Port)
	}
	if cfg.DatabasePath != "/data/pushrss.db" {
		t.Fatalf("unexpected DatabasePath: %q", cfg.DatabasePath)
	}
	if cfg.AdminPassword != "env-password" {
		t.Fatalf("expected env password to take precedence, got %q", cfg.AdminPassword)
	}
	if cfg.FetchIntervalSeconds == nil || *cfg.FetchIntervalSeconds != 900 {
		t.Fatalf("expected FetchIntervalSeconds=900, got %v", cfg.FetchIntervalSeconds)
	}
	if cfg.CheckInterval != 2*time.Minute {
		t.Fatalf("expected CheckInterval=2m, got %v", cfg.CheckInterval)
	}
	if cfg.WebDir != "./web/dist" {
		t.Fatalf("unexpected WebDir: %q", cfg.WebDir)
	}
	// Empty PUSHRSS_WORKERS in process env overrides file and falls back to default 4.
	if cfg.Workers != 4 {
		t.Fatalf("expected default Workers=4 when env is empty, got %d", cfg.Workers)
	}
	if !cfg.IsConfigured() {
		t.Fatalf("expected IsConfigured=true")
	}
}

func TestLoadAdminTokenFallback(t *testing.T) {
	cfg, err := LoadFromLookup(func(key string) (string, bool) {
		switch key {
		case "PUSHRSS_ADMIN_TOKEN":
			return "legacy-token", true
		case "PUSHRSS_MASTER_KEY":
			return "key", true
		default:
			return "", false
		}
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg.AdminPassword != "legacy-token" || !cfg.IsConfigured() {
		t.Fatalf("expected fallback to PUSHRSS_ADMIN_TOKEN, got %q", cfg.AdminPassword)
	}
}

func TestLoadValidationErrors(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
	}{
		{"invalid port zero", map[string]string{"PORT": "0"}},
		{"invalid port overflow", map[string]string{"PORT": "70000"}},
		{"invalid port alpha", map[string]string{"PORT": "abc"}},
		{"invalid workers zero", map[string]string{"PUSHRSS_WORKERS": "0"}},
		{"invalid workers neg", map[string]string{"PUSHRSS_WORKERS": "-2"}},
		{"invalid fetch zero", map[string]string{"PUSHRSS_FETCH_INTERVAL_MINUTES": "0"}},
		{"invalid fetch float", map[string]string{"PUSHRSS_FETCH_INTERVAL_MINUTES": "1.5"}},
		{"invalid fetch neg", map[string]string{"PUSHRSS_FETCH_INTERVAL_MINUTES": "-5"}},
		{"invalid fetch huge", map[string]string{"PUSHRSS_FETCH_INTERVAL_MINUTES": "999999999999999"}},
		{"invalid check zero", map[string]string{"PUSHRSS_CHECK_INTERVAL_MINUTES": "0"}},
		{"invalid check text", map[string]string{"PUSHRSS_CHECK_INTERVAL_MINUTES": "one"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := LoadFromLookup(func(k string) (string, bool) {
				v, ok := tc.env[k]
				return v, ok
			})
			if err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
		})
	}
}

func TestLoadMissingDotEnvIsIgnored(t *testing.T) {
	dir := t.TempDir()
	cfg, err := Load(filepath.Join(dir, "nonexistent.env"))
	if err != nil {
		t.Fatalf("expected missing .env to be ignored, got %v", err)
	}
	if cfg.Port <= 0 {
		t.Fatalf("expected valid default config")
	}
}

func TestListenAddrIPv6(t *testing.T) {
	cases := []struct {
		host string
		port int
		want string
	}{
		{"127.0.0.1", 8000, "127.0.0.1:8000"},
		{"0.0.0.0", 9090, "0.0.0.0:9090"},
		{"localhost", 8080, "localhost:8080"},
		{"::1", 8000, "[::1]:8000"},
		{"::", 8000, "[::]:8000"},
		{"2001:db8::1", 443, "[2001:db8::1]:443"},
	}
	for _, tc := range cases {
		cfg := Config{Host: tc.host, Port: tc.port}
		if got := cfg.ListenAddr(); got != tc.want {
			t.Errorf("ListenAddr(%q, %d) = %q, want %q", tc.host, tc.port, got, tc.want)
		}
	}
}
