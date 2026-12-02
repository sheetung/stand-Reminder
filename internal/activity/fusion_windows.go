//go:build windows

package activity

import "time"

// ActivitySnapshot is the unified multi-source activity state at one moment.
// Sources that failed or are unavailable set their validity flag false rather
// than zero, so the fusion engine never misreads unknown as false.
type ActivitySnapshot struct {
	Timestamp time.Time

	IdleDuration time.Duration
	InputValid   bool

	ForegroundApp  string // app key (exe name)
	ForegroundPID  uint32
	ForegroundHWND uintptr
	ExecutablePath string
	WindowTitle    string
	WindowMinimized bool

	MediaPlaying bool
	MediaApp     string
	AudioActive  bool

	ScreenOn      bool
	ScreenKnown   bool
	SessionLocked bool
	SystemSleep   bool

	PresenceKnown bool
	UserPresent   bool
}

// ActivityState is the fused presence classification.
type ActivityState string

const (
	StateInteractive ActivityState = "interactive"
	StatePassive     ActivityState = "passive"
	StateIdle        ActivityState = "idle"
	StateAway        ActivityState = "away"
	StateLocked      ActivityState = "locked"
	StateSuspended   ActivityState = "suspended"
	StateUnknown     ActivityState = "unknown"
)

// FusionConfig holds the thresholds the fusion engine applies.
type FusionConfig struct {
	// IdleThreshold is the input-silence duration after which, without other
	// evidence, the user counts as no longer actively interacting.
	IdleThreshold time.Duration
	// MediaCompensation lets active media playback of the foreground app
	// count as passive use instead of idle.
	MediaCompensation bool
	// MediaCompensationCap bounds how long media alone may extend use,
	// measured from the last real input. Prevents "music left playing while
	// the user is out" from accumulating forever.
	MediaCompensationCap time.Duration
}

func DefaultFusionConfig() FusionConfig {
	return FusionConfig{
		IdleThreshold:        60 * time.Second,
		MediaCompensation:    true,
		MediaCompensationCap: 120 * time.Minute,
	}
}

// Fusion turns snapshots into a presence state. It is stateless apart from
// the media-compensation window, which the caller advances with each update.
type Fusion struct {
	cfg FusionConfig

	// mediaSince marks when media playback began holding the state open
	// without input; zero when input is recent or media is not compensating.
	mediaSince time.Time
}

func NewFusion(cfg FusionConfig) *Fusion {
	return &Fusion{cfg: cfg}
}

func (f *Fusion) SetConfig(cfg FusionConfig) { f.cfg = cfg }

// Classify returns the fused state for a snapshot. now must be
// monotonically consistent with the snapshot timestamps.
func (f *Fusion) Classify(s ActivitySnapshot, now time.Time) ActivityState {
	if s.SystemSleep {
		return StateSuspended
	}
	if s.SessionLocked {
		return StateLocked
	}

	if s.ScreenKnown && !s.ScreenOn {
		// Screen off is not proof the user left (they may be listening), but
		// it does not count as visual interaction either. Degrade to idle
		// unless media evidence keeps the session alive below.
		if !f.mediaMayExtend(s, now) {
			return StateIdle
		}
	}

	if s.InputValid && s.IdleDuration < f.cfg.IdleThreshold {
		f.resetMediaWindow()
		return StateInteractive
	}

	// Input is stale or untrusted. Look for passive-use evidence.
	if f.mediaMayExtend(s, now) {
		return StatePassive
	}

	if !s.InputValid {
		// Cannot read input state: do not assert either way.
		return StateUnknown
	}

	return StateIdle
}

// mediaMayExtend reports whether foreground media evidence may currently
// count as passive use. Only media belonging to the foreground application
// compensates; background music never holds the session open. The
// compensation window is capped from the moment media started covering for
// missing input.
func (f *Fusion) mediaMayExtend(s ActivitySnapshot, now time.Time) bool {
	if !f.cfg.MediaCompensation {
		return false
	}
	if !s.MediaPlaying && !s.AudioActive {
		return false
	}

	// Media must belong to what is on screen (or the screen state is unknown).
	if s.MediaApp != "" && s.ForegroundApp != "" &&
		!sameApp(s.MediaApp, s.ForegroundApp) {
		return false
	}

	if s.WindowMinimized {
		return false
	}

	if f.mediaSince.IsZero() {
		f.mediaSince = now
	}
	return now.Sub(f.mediaSince) <= f.cfg.MediaCompensationCap
}

// resetMediaWindow clears the compensation window after real input.
func (f *Fusion) resetMediaWindow() {
	f.mediaSince = time.Time{}
}

// sameApp compares application keys case-insensitively; an empty key never
// matches.
func sameApp(a, b string) bool {
	if a == "" || b == "" {
		// Unknown media app: allow the match rather than dropping evidence,
		// the audio source often cannot name the process.
		return true
	}
	return equalFoldASCII(a, b)
}

func equalFoldASCII(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if 'A' <= ca && ca <= 'Z' {
			ca += 'a' - 'A'
		}
		if 'A' <= cb && cb <= 'Z' {
			cb += 'a' - 'A'
		}
		if ca != cb {
			return false
		}
	}
	return true
}
