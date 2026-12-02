package reminder

import (
	"testing"
	"time"

	"stand-reminder/internal/activity"
)

func TestNormalizeMode(t *testing.T) {
	if NormalizeMode("") != ModeClassic || NormalizeMode("bogus") != ModeClassic {
		t.Fatal("unknown modes must normalize to classic")
	}
	if NormalizeMode("smart") != ModeSmart || NormalizeMode("lenient") != ModeLenient {
		t.Fatal("valid modes must round-trip")
	}
}

func TestClassicModeIgnoresState(t *testing.T) {
	// Classic is byte-for-byte the old behavior: raw input idle regardless
	// of passive evidence or session state.
	snap := activity.ActivitySnapshot{
		InputValid:    true,
		IdleDuration:  30 * time.Second,
		MediaPlaying:  true,
		SessionLocked: true,
	}
	p := DetectPresence(ModeClassic, snap, activity.StatePassive, 60*time.Second)
	if p.EffectiveIdle != 30*time.Second || p.Present {
		t.Fatalf("classic must pass raw idle through: %+v", p)
	}
}

func TestSmartModePassiveCoversIdle(t *testing.T) {
	snap := activity.ActivitySnapshot{InputValid: true, IdleDuration: 3 * time.Minute}
	p := DetectPresence(ModeSmart, snap, activity.StatePassive, 60*time.Second)
	if !p.Present {
		t.Fatal("smart passive state must count as present")
	}
	if p.EffectiveIdle != 3*time.Minute {
		t.Fatalf("raw idle must be preserved: %s", p.EffectiveIdle)
	}
}

func TestSmartModeLockAndSuspendAreIdle(t *testing.T) {
	snap := activity.ActivitySnapshot{InputValid: true, IdleDuration: 5 * time.Second}
	threshold := 60 * time.Second

	p := DetectPresence(ModeSmart, snap, activity.StateLocked, threshold)
	if p.Present || p.EffectiveIdle < threshold {
		t.Fatalf("locked must not count as present: %+v", p)
	}

	p = DetectPresence(ModeSmart, snap, activity.StateSuspended, threshold)
	if p.Present || p.EffectiveIdle < threshold {
		t.Fatalf("suspended must not count as present: %+v", p)
	}
}

func TestSmartModeUnknownFallsBackToInput(t *testing.T) {
	snap := activity.ActivitySnapshot{InputValid: false, IdleDuration: 0}
	p := DetectPresence(ModeSmart, snap, activity.StateUnknown, 60*time.Second)
	if p.Present {
		t.Fatal("unknown evidence must not assert presence")
	}
}

func TestLenientModeCountsAnySession(t *testing.T) {
	snap := activity.ActivitySnapshot{InputValid: true, IdleDuration: 3 * time.Minute}
	threshold := 10 * time.Minute

	p := DetectPresence(ModeLenient, snap, activity.StateIdle, threshold)
	if !p.Present {
		t.Fatal("lenient counts low-interaction presence below threshold")
	}

	// Past the lenient threshold even lenient mode gives up.
	snap.IdleDuration = 11 * time.Minute
	p = DetectPresence(ModeLenient, snap, activity.StateIdle, threshold)
	if p.Present {
		t.Fatal("lenient must stop counting past its threshold")
	}
}

func TestLenientModeRespectsLock(t *testing.T) {
	snap := activity.ActivitySnapshot{InputValid: true, IdleDuration: 0}
	p := DetectPresence(ModeLenient, snap, activity.StateLocked, 10*time.Minute)
	if p.Present {
		t.Fatal("locked is locked in every mode")
	}
}
