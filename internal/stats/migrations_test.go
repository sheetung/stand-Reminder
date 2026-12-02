package stats

import (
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
