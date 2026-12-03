package config

import (
	"testing"
)

func TestDefaultIsValid(t *testing.T) {
	cfg := Default()
	if err := cfg.Validate(); err != nil {
		t.Fatalf("default config should be valid: %v", err)
	}
}

func TestValidateRejectsZeroRemindAfter(t *testing.T) {
	cfg := Default()
	cfg.RemindAfterMinutes = 0
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected validation error for remind_after_minutes")
	}
}

func TestValidateRejectsZeroIdleReset(t *testing.T) {
	cfg := Default()
	cfg.IdleResetMinutes = 0
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected validation error for idle_reset_minutes")
	}
}

func TestValidateRejectsZeroCheckInterval(t *testing.T) {
	cfg := Default()
	cfg.CheckIntervalSeconds = 0
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected validation error for check_interval_seconds")
	}
}

func TestValidateRejectsEmptyTitle(t *testing.T) {
	cfg := Default()
	cfg.NotificationTitle = ""
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected validation error for empty notification_title")
	}
}

func TestValidateRejectsEmptyMessage(t *testing.T) {
	cfg := Default()
	cfg.NotificationMessage = ""
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected validation error for empty notification_message")
	}
}

func TestValidateRejectsUnknownTheme(t *testing.T) {
	cfg := Default()
	cfg.Theme = "blue"
	if err := cfg.Validate(); err == nil {
		t.Fatal("expected validation error for unknown theme")
	}
}

func TestNormalizeThemeDefaultsToSystem(t *testing.T) {
	if got := NormalizeTheme(""); got != "system" {
		t.Fatalf("empty theme = %q, want system", got)
	}
	for _, theme := range ValidThemes {
		if got := NormalizeTheme(theme); got != theme {
			t.Fatalf("theme %q normalized to %q", theme, got)
		}
	}
}

func TestValidateAcceptsValidConfig(t *testing.T) {
	cfg := Config{
		RemindAfterMinutes:   30,
		IdleResetMinutes:     6,
		CheckIntervalSeconds: 4,
		NotificationTitle:    "Stand Reminder",
		NotificationMessage:  "Stretch",
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
}
