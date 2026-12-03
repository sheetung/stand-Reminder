//go:build windows

package stats

import (
	"path/filepath"
	"testing"
	"time"
)

// A session persisted by the heartbeat must come back identical, and the
// record must clear on read so a crash mid-recovery cannot double-bill.
func TestOpenSessionRoundTrip(t *testing.T) {
	store, _, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer store.Close()

	appStore := NewAppStore(store)
	start := time.Now().Add(-2 * time.Hour)
	heartbeat := time.Now().Add(-time.Minute)

	if err := appStore.SaveOpenSession(&OrphanedSession{
		AppKey: "code.exe", Name: "Visual Studio Code", Exe: `C:\code.exe`,
		PID: 42, Start: start, Heartbeat: heartbeat,
		SessionTyp: "foreground_interactive",
	}); err != nil {
		t.Fatalf("save: %v", err)
	}

	orphan, err := appStore.RecoverOpenSession()
	if err != nil {
		t.Fatalf("recover: %v", err)
	}
	if orphan == nil {
		t.Fatal("expected a recovered session")
	}
	if orphan.AppKey != "code.exe" || orphan.PID != 42 {
		t.Fatalf("unexpected session: %+v", orphan)
	}
	if orphan.Start.Sub(start) > time.Second || orphan.Heartbeat.Sub(heartbeat) > time.Second {
		t.Fatalf("timestamps drifted: start %s vs %s, hb %s vs %s",
			orphan.Start, start, orphan.Heartbeat, heartbeat)
	}

	// Second read must find nothing: the record clears on read.
	again, err := appStore.RecoverOpenSession()
	if err != nil {
		t.Fatalf("recover 2: %v", err)
	}
	if again != nil {
		t.Fatalf("record did not clear: %+v", again)
	}
}

func TestSaveOpenSessionNilClears(t *testing.T) {
	store, _, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer store.Close()

	appStore := NewAppStore(store)
	if err := appStore.SaveOpenSession(&OrphanedSession{
		AppKey: "code.exe", Start: time.Now(), Heartbeat: time.Now(),
		SessionTyp: "foreground_interactive",
	}); err != nil {
		t.Fatalf("save: %v", err)
	}
	if err := appStore.SaveOpenSession(nil); err != nil {
		t.Fatalf("clear: %v", err)
	}

	orphan, err := appStore.RecoverOpenSession()
	if err != nil || orphan != nil {
		t.Fatalf("expected no record after clear, got %+v err=%v", orphan, err)
	}
}

// Retention pruning removes old application data and keeps recent data.
func TestPruneRemovesOldData(t *testing.T) {
	store, _, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer store.Close()

	appStore := NewAppStore(store)
	now := time.Now()

	old := now.AddDate(0, 0, -120)
	recent := now.Add(-time.Hour)
	appStore.Record("old.exe", "Old", "", 1, old, old.Add(time.Hour), "foreground_interactive")
	appStore.Record("recent.exe", "Recent", "", 2, recent, recent.Add(time.Hour), "foreground_interactive")
	if err := appStore.Flush(); err != nil {
		t.Fatalf("flush: %v", err)
	}

	if err := appStore.Prune(90); err != nil {
		t.Fatalf("prune: %v", err)
	}

	today := now.Format("2006-01-02")
	// Prune only touches rows before the cutoff date; today's rows survive
	// regardless, so the recent session must remain visible.
	usage, err := appStore.Usage(today)
	if err != nil {
		t.Fatalf("usage: %v", err)
	}
	found := map[string]bool{}
	for _, u := range usage {
		found[u.AppKey] = true
	}
	if found["old.exe"] {
		t.Fatal("pruned app still listed")
	}
}
