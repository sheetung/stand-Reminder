//go:build windows

package activity

import (
	"testing"
	"time"
)

func TestFusionInteractiveOnRecentInput(t *testing.T) {
	f := NewFusion(DefaultFusionConfig())
	now := time.Now()

	s := ActivitySnapshot{Timestamp: now, InputValid: true, IdleDuration: 2 * time.Second}
	if got := f.Classify(s, now); got != StateInteractive {
		t.Fatalf("expected interactive, got %s", got)
	}
}

func TestFusionIdleWhenInputStale(t *testing.T) {
	f := NewFusion(DefaultFusionConfig())
	now := time.Now()

	s := ActivitySnapshot{Timestamp: now, InputValid: true, IdleDuration: 2 * time.Minute}
	if got := f.Classify(s, now); got != StateIdle {
		t.Fatalf("expected idle, got %s", got)
	}
}

func TestFusionLockedAndSuspended(t *testing.T) {
	f := NewFusion(DefaultFusionConfig())
	now := time.Now()

	locked := ActivitySnapshot{Timestamp: now, SessionLocked: true, InputValid: true}
	if got := f.Classify(locked, now); got != StateLocked {
		t.Fatalf("expected locked, got %s", got)
	}

	asleep := ActivitySnapshot{Timestamp: now, SystemSleep: true, SessionLocked: true}
	if got := f.Classify(asleep, now); got != StateSuspended {
		t.Fatalf("expected suspended, got %s", got)
	}
}

func TestFusionMediaCompensationPassive(t *testing.T) {
	cfg := DefaultFusionConfig()
	f := NewFusion(cfg)
	now := time.Now()

	// Watching a video in the foreground app, no input for 3 minutes.
	s := ActivitySnapshot{
		Timestamp:     now,
		InputValid:    true,
		IdleDuration:  3 * time.Minute,
		ForegroundApp: "msedge.exe",
		MediaPlaying:  true,
		MediaApp:      "msedge.exe",
	}
	if got := f.Classify(s, now); got != StatePassive {
		t.Fatalf("expected passive during media, got %s", got)
	}
}

func TestFusionBackgroundMusicDoesNotCompensate(t *testing.T) {
	cfg := DefaultFusionConfig()
	f := NewFusion(cfg)
	now := time.Now()

	// Music playing from a different app than the one in front: no compensation.
	s := ActivitySnapshot{
		Timestamp:     now,
		InputValid:    true,
		IdleDuration:  30 * time.Minute,
		ForegroundApp: "explorer.exe",
		MediaPlaying:  true,
		MediaApp:      "spotify.exe",
	}
	if got := f.Classify(s, now); got != StateIdle {
		t.Fatalf("background music must not compensate, got %s", got)
	}
}

func TestFusionMediaCapLimitsCompensation(t *testing.T) {
	cfg := DefaultFusionConfig()
	cfg.MediaCompensationCap = 5 * time.Minute
	f := NewFusion(cfg)
	start := time.Now()

	s := ActivitySnapshot{
		Timestamp:     start,
		InputValid:    true,
		IdleDuration:  2 * time.Minute,
		ForegroundApp: "vlc.exe",
		MediaPlaying:  true,
		MediaApp:      "vlc.exe",
	}

	// Within the cap: passive.
	if got := f.Classify(s, start.Add(4*time.Minute)); got != StatePassive {
		t.Fatalf("expected passive within cap, got %s", got)
	}
	// Past the cap: no longer compensating.
	if got := f.Classify(s, start.Add(10*time.Minute)); got != StateIdle {
		t.Fatalf("expected idle past media cap, got %s", got)
	}
}

func TestFusionInputResetsMediaWindow(t *testing.T) {
	cfg := DefaultFusionConfig()
	cfg.MediaCompensationCap = 5 * time.Minute
	f := NewFusion(cfg)
	start := time.Now()

	s := ActivitySnapshot{
		Timestamp:     start,
		InputValid:    true,
		IdleDuration:  2 * time.Minute,
		ForegroundApp: "vlc.exe",
		MediaPlaying:  true,
		MediaApp:      "vlc.exe",
	}
	if got := f.Classify(s, start); got != StatePassive {
		t.Fatalf("expected passive, got %s", got)
	}

	// Real input resets the window.
	active := s
	active.IdleDuration = 0
	if got := f.Classify(active, start.Add(1*time.Minute)); got != StateInteractive {
		t.Fatalf("expected interactive after input, got %s", got)
	}

	// Media can compensate for another full cap again.
	if got := f.Classify(s, start.Add(2*time.Minute)); got != StatePassive {
		t.Fatalf("expected passive after window reset, got %s", got)
	}
}

func TestFusionScreenOffWithoutMedia(t *testing.T) {
	f := NewFusion(DefaultFusionConfig())
	now := time.Now()

	s := ActivitySnapshot{
		Timestamp:   now,
		InputValid:  true,
		IdleDuration: 2 * time.Minute,
		ScreenKnown: true,
		ScreenOn:    false,
	}
	if got := f.Classify(s, now); got != StateIdle {
		t.Fatalf("expected idle with screen off, got %s", got)
	}
}

func TestFusionInvalidInputIsUnknown(t *testing.T) {
	f := NewFusion(DefaultFusionConfig())
	now := time.Now()

	s := ActivitySnapshot{Timestamp: now, InputValid: false}
	if got := f.Classify(s, now); got != StateUnknown {
		t.Fatalf("expected unknown with invalid input, got %s", got)
	}
}

func TestFusionDisabledCompensation(t *testing.T) {
	cfg := DefaultFusionConfig()
	cfg.MediaCompensation = false
	f := NewFusion(cfg)
	now := time.Now()

	s := ActivitySnapshot{
		Timestamp:     now,
		InputValid:    true,
		IdleDuration:  5 * time.Minute,
		ForegroundApp: "vlc.exe",
		MediaPlaying:  true,
		MediaApp:      "vlc.exe",
	}
	if got := f.Classify(s, now); got != StateIdle {
		t.Fatalf("expected idle with compensation disabled, got %s", got)
	}
}
