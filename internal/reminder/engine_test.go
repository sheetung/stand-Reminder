package reminder

import (
	"testing"
	"time"
)

func TestEngineAccumulatesWhileActive(t *testing.T) {
	engine := NewEngine(Config{
		RemindAfter:   15 * time.Second,
		IdleReset:     10 * time.Second,
		PauseAfter:    60 * time.Second,
		CheckInterval: 5 * time.Second,
	})

	result := engine.Update(2 * time.Second, 5 * time.Second)
	if result.State != StateActive {
		t.Fatalf("expected active state, got %s", result.State)
	}

	if result.Accumulated != 5*time.Second {
		t.Fatalf("unexpected accumulated: %s", result.Accumulated)
	}
}

func TestEngineResetsAfterIdleThreshold(t *testing.T) {
	engine := NewEngine(Config{
		RemindAfter:   60 * time.Second,
		IdleReset:     10 * time.Second,
		PauseAfter:    60 * time.Second,
		CheckInterval: 5 * time.Second,
	})

	engine.Update(1 * time.Second, 5 * time.Second)
	engine.Update(1 * time.Second, 5 * time.Second)
	result := engine.Update(10 * time.Second, 5 * time.Second)

	if result.State != StateIdleReset {
		t.Fatalf("expected idle reset, got %s", result.State)
	}

	if result.PreviousAccumulated != 10*time.Second {
		t.Fatalf("unexpected previous accumulated: %s", result.PreviousAccumulated)
	}
}

func TestEngineStaysActiveBeforePauseThreshold(t *testing.T) {
	engine := NewEngine(Config{
		RemindAfter:   60 * time.Second,
		IdleReset:     2 * time.Minute,
		PauseAfter:    60 * time.Second,
		CheckInterval: 5 * time.Second,
	})

	engine.Update(1 * time.Second, 5 * time.Second)
	result := engine.Update(7 * time.Second, 5 * time.Second)

	if result.State != StateActive {
		t.Fatalf("expected active state before pause threshold, got %s", result.State)
	}

	if result.Accumulated != 10*time.Second {
		t.Fatalf("unexpected accumulated: %s", result.Accumulated)
	}
}

func TestEnginePausesAfterPauseThreshold(t *testing.T) {
	engine := NewEngine(Config{
		RemindAfter:   60 * time.Second,
		IdleReset:     2 * time.Minute,
		PauseAfter:    60 * time.Second,
		CheckInterval: 5 * time.Second,
	})

	engine.Update(1 * time.Second, 5 * time.Second)
	result := engine.Update(60 * time.Second, 5 * time.Second)

	if result.State != StatePaused {
		t.Fatalf("expected paused state, got %s", result.State)
	}

	if result.Accumulated != 5*time.Second {
		t.Fatalf("unexpected accumulated: %s", result.Accumulated)
	}
}

func TestEngineTriggersReminderAndRestartsCycle(t *testing.T) {
	engine := NewEngine(Config{
		RemindAfter:   10 * time.Second,
		IdleReset:     20 * time.Second,
		PauseAfter:    60 * time.Second,
		CheckInterval: 5 * time.Second,
	})

	engine.Update(1 * time.Second, 5 * time.Second)
	result := engine.Update(1 * time.Second, 5 * time.Second)

	if result.State != StateReminderTriggered {
		t.Fatalf("expected reminder state, got %s", result.State)
	}

	if result.PreviousAccumulated != 10*time.Second {
		t.Fatalf("unexpected previous accumulated: %s", result.PreviousAccumulated)
	}

	next := engine.Update(1 * time.Second, 5 * time.Second)
	if next.Accumulated != 5*time.Second {
		t.Fatalf("expected new cycle to restart, got %s", next.Accumulated)
	}
}



func TestEngineClampsElapsed(t *testing.T) {
	engine := NewEngine(Config{
		RemindAfter:   60 * time.Second,
		IdleReset:     2 * time.Minute,
		PauseAfter:    60 * time.Second,
		CheckInterval: 5 * time.Second,
	})

	// A tick arriving very late (sleep resume, stall) counts at most one
	// interval, never the whole gap.
	result := engine.Update(1*time.Second, 3*time.Hour)
	if result.Accumulated != 5*time.Second {
		t.Fatalf("expected elapsed clamped to 5s, got %s", result.Accumulated)
	}
	if result.Worked != 5*time.Second {
		t.Fatalf("expected worked clamped to 5s, got %s", result.Worked)
	}

	// Negative elapsed is treated as zero.
	result = engine.Update(1*time.Second, -time.Minute)
	if result.Accumulated != 5*time.Second {
		t.Fatalf("expected negative elapsed treated as zero, got %s", result.Accumulated)
	}
}

func TestEngineIdleResetsContributeIdleTime(t *testing.T) {
	engine := NewEngine(Config{
		RemindAfter:   60 * time.Second,
		IdleReset:     10 * time.Second,
		PauseAfter:    60 * time.Second,
		CheckInterval: 5 * time.Second,
	})

	result := engine.Update(15 * time.Second, 5*time.Second)
	if result.Idled != 5*time.Second {
		t.Fatalf("expected idled 5s, got %s", result.Idled)
	}
	if result.Worked != 0 {
		t.Fatalf("expected no work time during idle reset, got %s", result.Worked)
	}
}

func TestEngineReminderTriggeredCountsAsWork(t *testing.T) {
	engine := NewEngine(Config{
		RemindAfter:   10 * time.Second,
		IdleReset:     20 * time.Second,
		PauseAfter:    60 * time.Second,
		CheckInterval: 5 * time.Second,
	})

	engine.Update(1*time.Second, 5*time.Second)
	result := engine.Update(1*time.Second, 5*time.Second)
	if result.State != StateReminderTriggered {
		t.Fatalf("expected reminder triggered, got %s", result.State)
	}
	if result.Worked != 5*time.Second {
		t.Fatalf("expected reminder-triggered tick to count as work, got %s", result.Worked)
	}
}
