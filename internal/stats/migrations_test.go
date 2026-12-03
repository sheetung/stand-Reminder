package stats

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"stand-reminder/internal/config"
)

func TestMigrateFreshDB(t *testing.T) {
	store, cfg, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer store.Close()

	if cfg.DetectionMode != "smart" {
		t.Fatalf("expected smart detection mode by default, got %q", cfg.DetectionMode)
	}
	if !cfg.AppTrackingEnabled {
		t.Fatal("expected app tracking enabled by default")
	}
	if !cfg.MediaCompensation {
		t.Fatal("expected media compensation enabled by default")
	}
	if cfg.IdleThresholdSeconds != config.Default().IdleThresholdSeconds {
		t.Fatalf("unexpected idle threshold: %d", cfg.IdleThresholdSeconds)
	}
}

func TestMigratePreservesExistingData(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.db")
	now := time.Now()

	store, _, err := Open(dbPath)
	if err != nil {
		t.Fatalf("first open: %v", err)
	}
	if err := store.AddDuration(now, CategoryWork, 300*time.Second); err != nil {
		t.Fatalf("add duration: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	store2, _, err := Open(dbPath)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer store2.Close()

	sum, err := store2.Summary("today", now)
	if err != nil {
		t.Fatalf("summary: %v", err)
	}
	// Slot-boundary truncation can lose a second; tolerate it.
	if sum.TotalWorkSeconds < 299 {
		t.Fatalf("expected work seconds preserved across migration, got %d", sum.TotalWorkSeconds)
	}
}

func TestThemePersistsAndLegacyConfigDefaultsToSystem(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test.db")
	store, cfg, err := Open(dbPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if cfg.Theme != "system" {
		t.Fatalf("default theme = %q, want system", cfg.Theme)
	}
	cfg.Theme = "light"
	if err := store.SaveConfig(cfg); err != nil {
		t.Fatalf("save theme: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	store, cfg, err = Open(dbPath)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	if cfg.Theme != "light" {
		t.Fatalf("persisted theme = %q, want light", cfg.Theme)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	// Simulate a pre-theme installation by removing the additive column. The
	// saved reminder settings must survive, and its default remains system.
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open raw db: %v", err)
	}
	if _, err := db.Exec(`ALTER TABLE app_settings DROP COLUMN theme`); err != nil {
		t.Fatalf("drop theme: %v", err)
	}
	if _, err := db.Exec(`PRAGMA user_version = 1`); err != nil {
		t.Fatalf("set legacy version: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close raw db: %v", err)
	}
	store, cfg, err = Open(dbPath)
	if err != nil {
		t.Fatalf("migrate legacy db: %v", err)
	}
	defer store.Close()
	if cfg.Theme != "system" || cfg.RemindAfterMinutes != config.Default().RemindAfterMinutes {
		t.Fatalf("legacy migration changed settings: %+v", cfg)
	}
}

func TestMigrateIsIdempotent(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test.db")

	for i := 0; i < 3; i++ {
		store, _, err := Open(dbPath)
		if err != nil {
			t.Fatalf("open %d: %v", i, err)
		}
		if err := store.Close(); err != nil {
			t.Fatalf("close %d: %v", i, err)
		}
	}
}
