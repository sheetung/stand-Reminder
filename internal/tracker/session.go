//go:build windows

// Package tracker records application usage sessions from foreground-change
// events and periodic state samples.
//
// The session machine borrows the reference designs' core ideas: a noise
// floor that absorbs sub-threshold switches into the preceding session, and
// closing sessions at the last real evidence (last input) when an unaccounted
// gap appears, so suspend or crash time is never billed.
package tracker

import (
	"sort"
	"strings"
	"sync"
	"time"

	"stand-reminder/internal/activity"
)

// NoiseFloor is how short a foreground focus may be and still be absorbed
// into the preceding session rather than recorded.
const NoiseFloor = 5 * time.Second

// SessionType classifies how an application was used.
type SessionType string

const (
	TypeForegroundInteractive SessionType = "foreground_interactive"
	TypeForegroundPassive     SessionType = "foreground_passive"
	TypeForegroundIdle        SessionType = "foreground_idle"
	TypeBackgroundMedia       SessionType = "background_media"
	TypeBackgroundRunning     SessionType = "background_running"
)

// Session is one recorded application usage interval.
type Session struct {
	AppKey     string
	Name       string
	ExePath    string
	PID        uint32
	Start      time.Time
	End        time.Time
	Type       SessionType
	WindowOnTop bool
}

// Duration is the session length in milliseconds.
func (s Session) Duration() time.Duration { return s.End.Sub(s.Start) }

// Tracker accumulates sessions in memory and hands closed sessions to a sink
// (the store) in batches. It is safe for concurrent use.
//
// Delivery lags one session behind: the finalized `prev` session is held so a
// sub-noise-floor blip can be absorbed into it and an adjacent same-app
// session can merge with it. It is delivered when a different app's session
// finalizes, on a system event, on SetTracking(false), or on Flush.
type Tracker struct {
	mu sync.Mutex

	appInfo    map[string]appRecord
	open       *openSession
	prev       *Session // finalized, not yet delivered; may absorb blips
	lastEvent  time.Time
	sink       func([]Session)
	trackingOn bool
	excluded   map[string]bool
	now        func() time.Time
}

type appRecord struct {
	name    string
	exePath string
	pid     uint32
}

// openSession is the session currently accumulating.
type openSession struct {
	appKey     string
	name       string
	exePath    string
	pid        uint32
	start      time.Time
	lastInput  time.Time
	passive    bool // media has been holding it open
	passiveSince time.Time
}

func NewTracker(sink func([]Session)) *Tracker {
	return &Tracker{
		appInfo:    make(map[string]appRecord),
		sink:       sink,
		trackingOn: true,
		excluded:   make(map[string]bool),
		now:        time.Now,
	}
}

// SetTracking enables or disables session recording (settings toggle).
// Disabling closes the open session and delivers what has been finalized.
func (t *Tracker) SetTracking(on bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.trackingOn = on
	if !on {
		t.closeOpenLocked(t.now())
		t.deliverPrevLocked()
	}
}

// SetExcludedApps replaces the exclusion list (lower-cased app keys).
func (t *Tracker) SetExcludedApps(keys []string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.excluded = make(map[string]bool, len(keys))
	for _, k := range keys {
		k = strings.ToLower(strings.TrimSpace(k))
		if k != "" {
			t.excluded[k] = true
		}
	}
}

// OnForeground records a foreground change. It ends the open session (if any)
// and opens a new one, applying the noise floor: a focus shorter than the
// floor that is followed by returning to the same app merges back.
func (t *Tracker) OnForeground(info activity.ForegroundInfo, at time.Time, lastInput time.Time) {
	if info.AppKey() == "" {
		return
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	t.lastEvent = at

	if !t.trackingOn || t.excluded[info.AppKey()] {
		t.closeOpenLocked(at)
		return
	}

	t.closeOpenLocked(at)

	t.open = &openSession{
		appKey:    info.AppKey(),
		name:      info.DisplayName,
		exePath:   info.Executable,
		pid:       info.PID,
		start:     at,
		lastInput: lastInput,
	}
	if info.DisplayName != "" {
		t.appInfo[info.AppKey()] = appRecord{name: info.DisplayName, exePath: info.Executable, pid: info.PID}
	}
}

// OnTick advances the open session with the current activity state. Called
// on the low-frequency poll (1s). It reclassifies the session type and
// closes it when the state machine says presence ended.
func (t *Tracker) OnTick(state activity.ActivityState, at time.Time, lastInput time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.open == nil {
		return
	}

	switch state {
	case activity.StateSuspended, activity.StateLocked:
		t.closeOpenLocked(at)
	case activity.StateInteractive:
		t.open.lastInput = lastInput
		t.open.passive = false
	case activity.StatePassive:
		if !t.open.passive {
			t.open.passive = true
			t.open.passiveSince = at
		}
	case activity.StateIdle, activity.StateAway:
		// Idle short of a state change keeps the session; away closes it.
		if state == activity.StateAway {
			t.closeOpenLocked(t.open.lastInput)
		}
	}
}

// OnSystemEvent closes the open session at the event time (lock, suspend,
// shutdown) and delivers what has been finalized: nothing after the event is
// witnessed, so nothing after it is merged into.
func (t *Tracker) OnSystemEvent(at time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.closeOpenLocked(at)
	t.deliverPrevLocked()
}

// Flush closes any open session at `at` and delivers pending sessions.
// Called on clean shutdown.
func (t *Tracker) Flush(at time.Time) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.closeOpenLocked(at)
	t.deliverPrevLocked()
}
// closeOpenLocked ends the open session. A focus shorter than the noise
// floor is absorbed into the preceding same-app session when one is
// contiguous (returning to the app in front); otherwise it is dropped.
// Sessions at or past the floor are finalized and delivered.
func (t *Tracker) closeOpenLocked(at time.Time) {
	open := t.open
	t.open = nil
	if open == nil {
		return
	}

	if at.Sub(open.start) < NoiseFloor {
		// Absorb: extend the previous session over the blip if it is the
		// same app and adjacent, otherwise drop the blip entirely.
		if t.prev != nil && t.prev.AppKey == open.appKey &&
			!open.start.Before(t.prev.End) && open.start.Sub(t.prev.End) <= NoiseFloor {
			t.prev.End = at
			return
		}
		return
	}

	s := Session{
		AppKey:  open.appKey,
		Name:    open.name,
		ExePath: open.exePath,
		PID:     open.pid,
		Start:   open.start,
		End:     at,
	}
	if open.passive {
		s.Type = TypeForegroundPassive
	} else {
		s.Type = TypeForegroundInteractive
	}

	// Merge into prev when the same app continues (reclassification).
	if t.prev != nil && t.prev.AppKey == s.AppKey && t.prev.Type == s.Type &&
		!s.Start.Before(t.prev.End) && s.Start.Sub(t.prev.End) <= NoiseFloor {
		t.prev.End = s.End
		return
	}
	// A different app finalized: prev can no longer absorb or merge, so it
	// goes out; this session becomes the absorber.
	t.deliverPrevLocked()
	t.prev = &s
}

// deliverPrevLocked hands the finalized previous session to the sink.
func (t *Tracker) deliverPrevLocked() {
	if t.prev == nil {
		return
	}
	if t.sink != nil {
		t.sink([]Session{*t.prev})
	}
	t.prev = nil
}

// KnownApps returns the display names of every app seen, for the store.
func (t *Tracker) KnownApps() map[string]string {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make(map[string]string, len(t.appInfo))
	for k, v := range t.appInfo {
		out[k] = v.name
	}
	return out
}

// OpenSnapshot describes the currently open session, for the crash-recovery
// heartbeat. Nil when nothing is open.
type OpenSnapshot struct {
	AppKey string
	Name   string
	Exe    string
	PID    uint32
	Start  time.Time
	Type   SessionType
}

// OpenSession returns the open session as of `at`. The heartbeat persists
// it so an abnormal exit loses at most one heartbeat interval.
func (t *Tracker) OpenSession() *OpenSnapshot {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.open == nil {
		return nil
	}
	typ := TypeForegroundInteractive
	if t.open.passive {
		typ = TypeForegroundPassive
	}
	return &OpenSnapshot{
		AppKey: t.open.appKey,
		Name:   t.open.name,
		Exe:    t.open.exePath,
		PID:    t.open.pid,
		Start:  t.open.start,
		Type:   typ,
	}
}

// SplitAcrossDays cuts a session at local midnight boundaries so statistics
// aggregate by date correctly.
func SplitAcrossDays(s Session) []Session {
	dayStart := func(t time.Time) time.Time {
		y, m, d := t.Date()
		return time.Date(y, m, d, 0, 0, 0, 0, t.Location())
	}

	start := s.Start
	var out []Session
	for {
		end := dayStart(start).Add(24 * time.Hour)
		if !s.End.After(end) {
			out = append(out, Session{AppKey: s.AppKey, Name: s.Name, ExePath: s.ExePath, PID: s.PID, Start: start, End: s.End, Type: s.Type, WindowOnTop: s.WindowOnTop})
			break
		}
		out = append(out, Session{AppKey: s.AppKey, Name: s.Name, ExePath: s.ExePath, PID: s.PID, Start: start, End: end, Type: s.Type, WindowOnTop: s.WindowOnTop})
		start = end
	}
	return out
}

// MergeAdjacent merges adjacent same-app same-type sessions whose gap is at
// most maxGap (used for timeline display).
func MergeAdjacent(sessions []Session, maxGap time.Duration) []Session {
	if len(sessions) < 2 {
		return sessions
	}
	sorted := make([]Session, len(sessions))
	copy(sorted, sessions)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Start.Before(sorted[j].Start) })

	out := []Session{sorted[0]}
	for _, s := range sorted[1:] {
		last := &out[len(out)-1]
		if s.AppKey == last.AppKey && s.Type == last.Type && s.Start.Sub(last.End) <= maxGap {
			last.End = s.End
			continue
		}
		out = append(out, s)
	}
	return out
}
