package config

import "fmt"

type Config struct {
	RemindAfterMinutes   int    `json:"remind_after_minutes"`
	IdleResetMinutes     int    `json:"idle_reset_minutes"`
	CheckIntervalSeconds int    `json:"check_interval_seconds"`
	NotificationTitle    string `json:"notification_title"`
	NotificationMessage  string `json:"notification_message"`
	Theme                string `json:"theme"`

	// Activity tracking settings (schema version 1).
	// DetectionMode selects the reminder fusion strategy: classic, smart, lenient.
	DetectionMode               string `json:"detection_mode"`
	IdleThresholdSeconds        int    `json:"idle_threshold_seconds"`
	MediaCompensation           bool   `json:"media_compensation"`
	MediaCompensationCapMinutes int    `json:"media_compensation_cap_minutes"`
	AppTrackingEnabled          bool   `json:"app_tracking_enabled"`
	AudioDetectionEnabled       bool   `json:"audio_detection_enabled"`
	ExcludedApps                string `json:"excluded_apps"`
	DataRetentionDays           int    `json:"data_retention_days"`
	RecordWindowTitles          bool   `json:"record_window_titles"`
}

// ValidDetectionModes lists the reminder detection modes in UI order.
var ValidDetectionModes = []string{"classic", "smart", "lenient"}

func NormalizeDetectionMode(mode string) string {
	for _, m := range ValidDetectionModes {
		if m == mode {
			return m
		}
	}
	return "classic"
}

// ValidThemes lists the appearance preferences in UI order.
var ValidThemes = []string{"system", "dark", "light"}

func NormalizeTheme(theme string) string {
	for _, candidate := range ValidThemes {
		if candidate == theme {
			return candidate
		}
	}
	return "system"
}

func Default() Config {
	return Config{
		RemindAfterMinutes:   45,
		IdleResetMinutes:     5,
		CheckIntervalSeconds: 5,
		NotificationTitle:    "Stand Reminder",
		NotificationMessage:  "You've been active for a while. Time to stand up and stretch.",
		Theme:                "system",

		DetectionMode:               "smart",
		IdleThresholdSeconds:        60,
		MediaCompensation:           true,
		MediaCompensationCapMinutes: 120,
		AppTrackingEnabled:          true,
		AudioDetectionEnabled:       false,
		ExcludedApps:                "",
		DataRetentionDays:           90,
		RecordWindowTitles:          false,
	}
}

func (c Config) Validate() error {
	if c.RemindAfterMinutes <= 0 {
		return fmt.Errorf("remind_after_minutes must be greater than 0")
	}

	if c.IdleResetMinutes <= 0 {
		return fmt.Errorf("idle_reset_minutes must be greater than 0")
	}

	if c.CheckIntervalSeconds <= 0 {
		return fmt.Errorf("check_interval_seconds must be greater than 0")
	}

	if c.NotificationTitle == "" {
		return fmt.Errorf("notification_title must not be empty")
	}

	if c.NotificationMessage == "" {
		return fmt.Errorf("notification_message must not be empty")
	}

	// Empty theme is accepted for backward compatibility and read as system.
	if c.Theme != "" && NormalizeTheme(c.Theme) != c.Theme {
		return fmt.Errorf("theme must be one of %v", ValidThemes)
	}

	// Empty detection_mode is accepted for backward compatibility and read as
	// "classic" wherever the mode is consumed.
	if c.DetectionMode != "" && NormalizeDetectionMode(c.DetectionMode) != c.DetectionMode {
		return fmt.Errorf("detection_mode must be one of %v", ValidDetectionModes)
	}

	if c.IdleThresholdSeconds < 0 {
		return fmt.Errorf("idle_threshold_seconds must not be negative")
	}

	// Zero means "not set" (JSON omitted the field); the default applies.
	if c.MediaCompensationCapMinutes != 0 &&
		(c.MediaCompensationCapMinutes < 1 || c.MediaCompensationCapMinutes > 480) {
		return fmt.Errorf("media_compensation_cap_minutes must be between 1 and 480")
	}

	if c.DataRetentionDays < 0 {
		return fmt.Errorf("data_retention_days must not be negative")
	}

	return nil
}
