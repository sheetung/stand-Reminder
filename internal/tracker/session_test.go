//go:build windows

package tracker

import (
	"testing"
	"time"

	"stand-reminder/internal/activity"
)

func TestTrackerRecordsSessionAboveNoiseFloor(t *testing.T) {
	var got []Session
	tr := NewTracker(func(s []Session) { got = append(got, s...) })
	start := time.Now()

	info := activity.ForegroundInfo{ExeName: "code.exe", DisplayName: "Visual Studio Code", Executable: "C:\\code.exe", PID: 100}
	tr.OnForeground(info, start, start)

	// Stay 30 seconds, then switch away; flush delivers the held session.
	tr.OnForeground(activity.ForegroundInfo{ExeName: "msedge.exe", DisplayName: "Microsoft Edge"}, start.Add(30*time.Second), start.Add(30*time.Second))
	tr.Flush(start.Add(31 * time.Second))

	if len(got) != 1 {
		t.Fatalf("expected 1 session, got %d: %+v", len(got), got)
	}
	s := got[0]
	if s.AppKey != "code.exe" || s.Type != TypeForegroundInteractive {
		t.Fatalf("unexpected session: %+v", s)
	}
	if s.Duration() != 30*time.Second {
		t.Fatalf("unexpected duration: %s", s.Duration())
	}
}

func TestTrackerNoiseFloorAbsorbsShortFocus(t *testing.T) {
	var got []Session
	tr := NewTracker(func(s []Session) { got = append(got, s...) })
	start := time.Now()

	tr.OnForeground(activity.ForegroundInfo{ExeName: "code.exe"}, start, start)
	// A 2-second blip to another app: absorbed, not recorded.
	tr.OnForeground(activity.ForegroundInfo{ExeName: "calc.exe"}, start.Add(10*time.Second), start.Add(10*time.Second))
	tr.OnForeground(activity.ForegroundInfo{ExeName: "code.exe"}, start.Add(12*time.Second), start.Add(12*time.Second))
	// Final switch away after 30 more seconds.
	tr.OnForeground(activity.ForegroundInfo{ExeName: "msedge.exe"}, start.Add(42*time.Second), start.Add(42*time.Second))
	tr.Flush(start.Add(43 * time.Second))

	// code.exe's two stretches merge into one 42-second session; calc.exe
	// (2s, below the floor) was absorbed into it.
	if len(got) != 1 {
		t.Fatalf("expected 1 session, got %d: %+v", len(got), got)
	}
	if got[0].AppKey != "code.exe" || got[0].Duration() != 42*time.Second {
		t.Fatalf("unexpected session: %+v", got[0])
	}
}

func TestTrackerLockClosesSession(t *testing.T) {
	var got []Session
	tr := NewTracker(func(s []Session) { got = append(got, s...) })
	start := time.Now()

	tr.OnForeground(activity.ForegroundInfo{ExeName: "code.exe"}, start, start)
	tr.OnSystemEvent(start.Add(20 * time.Minute)) // lock

	if len(got) != 1 || got[0].Duration() != 20*time.Minute {
		t.Fatalf("expected 20-minute session closed by lock, got %+v", got)
	}
}

func TestTrackerExcludedApps(t *testing.T) {
	var got []Session
	tr := NewTracker(func(s []Session) { got = append(got, s...) })
	tr.SetExcludedApps([]string{"screencloud.exe"})
	start := time.Now()

	tr.OnForeground(activity.ForegroundInfo{ExeName: "ScreenCloud.exe"}, start, start)
	tr.OnForeground(activity.ForegroundInfo{ExeName: "code.exe"}, start.Add(60*time.Second), start.Add(60*time.Second))
	tr.Flush(start.Add(61 * time.Second))

	for _, s := range got {
		if s.AppKey == "screencloud.exe" {
			t.Fatalf("excluded app recorded: %+v", s)
		}
	}
	if len(got) == 0 {
		t.Fatal("non-excluded app was not recorded either")
	}
}

func TestTrackerSetTrackingClosesAndStops(t *testing.T) {
	var got []Session
	tr := NewTracker(func(s []Session) { got = append(got, s...) })
	start := time.Now()
	now := start
	tr.now = func() time.Time { return now }

	tr.OnForeground(activity.ForegroundInfo{ExeName: "code.exe"}, start, start)
	// Advance the session past the noise floor first.
	now = start.Add(30 * time.Second)
	tr.OnTick(activity.StateInteractive, now, now)
	tr.SetTracking(false) // closes the 30-second session and delivers it

	// Further foreground changes are ignored while tracking is off.
	tr.OnForeground(activity.ForegroundInfo{ExeName: "msedge.exe"}, start.Add(60*time.Second), start.Add(60*time.Second))

	if len(got) != 1 || got[0].AppKey != "code.exe" || got[0].Duration() != 30*time.Second {
		t.Fatalf("expected the pre-disable session closed at disable, got %+v", got)
	}
}

func TestSplitAcrossDays(t *testing.T) {
	start := time.Date(2026, 12, 1, 23, 0, 0, 0, time.Local)
	end := start.Add(3 * time.Hour)
	s := Session{AppKey: "code.exe", Start: start, End: end, Type: TypeForegroundInteractive}

	parts := SplitAcrossDays(s)
	if len(parts) != 2 {
		t.Fatalf("expected 2 parts across midnight, got %d", len(parts))
	}
	if !parts[0].End.Equal(time.Date(2026, 12, 2, 0, 0, 0, 0, time.Local)) {
		t.Fatalf("first part should end at midnight: %s", parts[0].End)
	}
	total := time.Duration(0)
	for _, p := range parts {
		total += p.Duration()
	}
	if total != 3*time.Hour {
		t.Fatalf("split lost time: %s", total)
	}
}

func TestMergeAdjacent(t *testing.T) {
	start := time.Now()
	sessions := []Session{
		{AppKey: "code.exe", Start: start, End: start.Add(10 * time.Minute), Type: TypeForegroundInteractive},
		{AppKey: "code.exe", Start: start.Add(12 * time.Minute), End: start.Add(30 * time.Minute), Type: TypeForegroundInteractive},
		{AppKey: "msedge.exe", Start: start.Add(30 * time.Minute), End: start.Add(40 * time.Minute), Type: TypeForegroundInteractive},
	}

	merged := MergeAdjacent(sessions, 3*time.Minute)
	if len(merged) != 2 {
		t.Fatalf("expected 2 merged sessions, got %d", len(merged))
	}
	if merged[0].Duration() != 30*time.Minute {
		t.Fatalf("merge should extend end: %s", merged[0].Duration())
	}
}
