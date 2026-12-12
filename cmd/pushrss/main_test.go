package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pushrss/internal/config"
	"pushrss/internal/db"
)

func TestCLIMigrateAndBackupSubcommands(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "cli.db")
	snapPath := filepath.Join(dir, "cli-backup.db")

	t.Setenv("DATABASE_PATH", dbPath)

	var out, errBuf bytes.Buffer
	if err := run(context.Background(), []string{"migrate"}, &out, &errBuf); err != nil {
		t.Fatalf("migrate failed: %v", err)
	}
	if !strings.Contains(out.String(), "数据库迁移完成") {
		t.Fatalf("unexpected migrate output: %q", out.String())
	}

	// Seed a feed to verify backup carries data.
	d, err := db.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	repos := db.NewRepositories(d)
	if _, err := repos.Feeds.Save(context.Background(), db.Feed{
		ID: "f1", URL: "https://cli.example/rss", Title: "CLI Feed", NotificationLimit: 10,
		Enabled: true, IntervalSeconds: 1800, NextFetchAt: 0, CreatedAt: 1, UpdatedAt: 1,
	}); err != nil {
		_ = d.Close()
		t.Fatal(err)
	}
	_ = d.Close()

	// Backup usage error when missing path.
	if err := run(context.Background(), []string{"backup"}, &out, &errBuf); err == nil {
		t.Fatal("expected error for backup without destination")
	}

	out.Reset()
	if err := run(context.Background(), []string{"backup", snapPath}, &out, &errBuf); err != nil {
		t.Fatalf("backup failed: %v", err)
	}
	if !strings.Contains(out.String(), "数据库一致性备份已生成") {
		t.Fatalf("unexpected backup output: %q", out.String())
	}

	// Open snapshot and verify row exists.
	snapDB, err := db.Open(snapPath)
	if err != nil {
		t.Fatal(err)
	}
	defer snapDB.Close()
	got, err := db.NewRepositories(snapDB).Feeds.Get(context.Background(), "f1")
	if err != nil || got == nil || got.Title != "CLI Feed" {
		t.Fatalf("snapshot missing seeded feed: %+v, err=%v", got, err)
	}

	// Unknown subcommand fails.
	if err := run(context.Background(), []string{"unknown"}, &out, &errBuf); err == nil {
		t.Fatal("expected error for unknown subcommand")
	}
}

func TestRuntimeAssemblyPersistenceAndUnconfiguredMode(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "runtime.db")
	masterKey := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("a", 32)))

	cfg := config.Config{
		Host:          "127.0.0.1",
		Port:          0,
		DatabasePath:  dbPath,
		MasterKey:     masterKey,
		AdminPassword: "short",
		CheckInterval: time.Minute,
		Workers:       2,
	}

	// 1. Start runtime, create a channel, close cleanly.
	ctx1, cancel1 := context.WithCancel(context.Background())
	rt1, err := buildRuntime(ctx1, cfg, nil)
	if err != nil {
		cancel1()
		t.Fatalf("buildRuntime 1 failed: %v", err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "http://localhost/api/channels", strings.NewReader(`{"name":"重启测试","type":"telegram","target":"123","token":"123:test"}`))
	req.Header.Set("Authorization", "Bearer short")
	req.Header.Set("Content-Type", "application/json")
	rt1.Handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		cancel1()
		_ = rt1.Close()
		t.Fatalf("expected 201 creating channel, got %d %s", rec.Code, rec.Body.String())
	}
	var created map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	id := created["id"].(string)

	cancel1()
	if err := rt1.Close(); err != nil {
		t.Fatalf("rt1.Close failed: %v", err)
	}

	// 2. Reopen runtime and confirm channel persisted.
	ctx2, cancel2 := context.WithCancel(context.Background())
	rt2, err := buildRuntime(ctx2, cfg, nil)
	if err != nil {
		cancel2()
		t.Fatalf("buildRuntime 2 failed: %v", err)
	}
	defer func() {
		cancel2()
		_ = rt2.Close()
	}()

	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest("GET", "http://localhost/api/channels", nil)
	req2.Header.Set("Authorization", "Bearer short")
	rt2.Handler.ServeHTTP(rec2, req2)
	if rec2.Code != 200 || !strings.Contains(rec2.Body.String(), id) {
		t.Fatalf("channel did not persist across restart: %d %s", rec2.Code, rec2.Body.String())
	}

	// 3. Unconfigured runtime serves /health (200) and /api/status (503).
	unconfCfg := cfg
	unconfCfg.AdminPassword = ""
	rt3, err := buildRuntime(context.Background(), unconfCfg, nil)
	if err != nil {
		t.Fatalf("unconfigured buildRuntime failed: %v", err)
	}
	defer rt3.Close()

	hRec := httptest.NewRecorder()
	rt3.Handler.ServeHTTP(hRec, httptest.NewRequest("GET", "http://localhost/health", nil))
	if hRec.Code != 200 {
		t.Fatalf("expected 200 /health in unconfigured mode, got %d", hRec.Code)
	}
	aRec := httptest.NewRecorder()
	rt3.Handler.ServeHTTP(aRec, httptest.NewRequest("GET", "http://localhost/api/status", nil))
	if aRec.Code != 503 {
		t.Fatalf("expected 503 /api/status in unconfigured mode, got %d", aRec.Code)
	}
}
