package reminder

import (
	"stand-reminder/internal/activity"
	"time"
)

// Mode selects how presence is decided before the state machine runs.
type Mode string

const (
	// ModeClassic is the legacy keyboard/mouse-idle-only behavior.
	ModeClassic Mode = "classic"
	// ModeSmart fuses input with foreground/media/system evidence and is
	// the recommended default after upgrade.
	ModeSmart Mode = "smart"
	// ModeLenient counts any witnessed presence (foreground activity,
	// unlocked session) toward sedentary time with a long idle threshold.
	// For low-interaction scenarios: reading documents, watching courses.
	ModeLenient Mode = "lenient"
)

// NormalizeMode maps unknown or empty modes to classic.
func NormalizeMode(m string) Mode {
	switch Mode(m) {
	case ModeSmart, ModeLenient:
		return Mode(m)
	default:
		return ModeClassic
	}
}

// Presence is what a detection mode feeds into the engine: the effective
// idle duration (how long no evidence of use has existed) plus whether the
// user is considered present right now.
type Presence struct {
	// EffectiveIdle is the engine's idle input. Modes shrink the raw input
	// idle when other evidence (media, foreground activity) covers the
	// silence, and extend it when the session is locked or suspended.
	EffectiveIdle time.Duration
	// Present means "count this tick toward sedentary time" even if
	// EffectiveIdle alone would say idle.
	Present bool
}

// DetectPresence turns a fused activity snapshot into engine input
// according to the selected mode.
//
// classic ignores everything but input idle — byte-for-byte the old
// behavior. smart treats locked/suspended sessions as certainly idle and
// lets the fusion engine's passive state cover input silence. lenient
// treats any unlocked, non-suspended session as presence until the idle
// threshold — several times the classic pause threshold — expires.
func DetectPresence(mode Mode, snap activity.ActivitySnapshot, state activity.ActivityState, idleThreshold time.Duration) Presence {
	switch mode {
	case ModeSmart:
		switch state {
		case activity.StateSuspended:
			return Presence{EffectiveIdle: maxDuration(snap.IdleDuration, idleThreshold)}
		case activity.StateLocked:
			return Presence{EffectiveIdle: maxDuration(snap.IdleDuration, idleThreshold)}
		case activity.StatePassive:
			// Media/screen evidence covers the silence: the user is at the
			// machine but not typing. Present, with raw idle preserved so
			// the engine's idle-reset logic still sees real absence when
			// evidence ends.
			return Presence{EffectiveIdle: snap.IdleDuration, Present: true}
		case activity.StateInteractive:
			return Presence{EffectiveIdle: snap.IdleDuration, Present: true}
		case activity.StateAway, activity.StateIdle:
			return Presence{EffectiveIdle: snap.IdleDuration}
		default:
			// Unknown evidence: fall back to raw input only.
			return Presence{EffectiveIdle: snap.IdleDuration}
		}

	case ModeLenient:
		switch state {
		case activity.StateSuspended, activity.StateLocked:
			return Presence{EffectiveIdle: maxDuration(snap.IdleDuration, idleThreshold)}
		default:
			// Any witnessed session counts until the lenient threshold
			// passes; the mode deliberately overcounts for low-interaction
			// use rather than losing reading/course time.
			if snap.IdleDuration >= idleThreshold {
				return Presence{EffectiveIdle: snap.IdleDuration}
			}
			return Presence{EffectiveIdle: snap.IdleDuration, Present: true}
		}

	default: // ModeClassic and anything unrecognized
		return Presence{EffectiveIdle: snap.IdleDuration}
	}
}

func maxDuration(a, b time.Duration) time.Duration {
	if a > b {
		return a
	}
	return b
}
