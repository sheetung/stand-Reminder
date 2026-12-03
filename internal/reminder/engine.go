package reminder

import "time"

type Config struct {
	RemindAfter   time.Duration
	IdleReset     time.Duration
	PauseAfter    time.Duration
	CheckInterval time.Duration
}

type State string

const (
	StateActive            State = "active"
	StatePaused            State = "paused"
	StateIdle              State = "idle"
	StateIdleReset         State = "idle_reset"
	StateReminderTriggered State = "reminder_triggered"
)

type UpdateResult struct {
	State               State
	Accumulated         time.Duration
	PreviousAccumulated time.Duration
	Remaining           time.Duration
	// Worked is how long this update contributes to work-time statistics.
	// It is zero for idle and idle_reset, and elapsed for active and
	// reminder_triggered (time spent responding to a reminder is still work).
	Worked time.Duration
	// Idled is how long this update contributes to idle-time statistics.
	Idled time.Duration
}

type Engine struct {
	remindAfter   time.Duration
	idleReset     time.Duration
	pauseAfter    time.Duration
	checkInterval time.Duration
	accumulated   time.Duration
}

func NewEngine(cfg Config) *Engine {
	pauseAfter := cfg.PauseAfter
	if pauseAfter <= 0 {
		pauseAfter = 60 * time.Second
	}

	return &Engine{
		remindAfter:   cfg.RemindAfter,
		idleReset:     cfg.IdleReset,
		pauseAfter:    pauseAfter,
		checkInterval: cfg.CheckInterval,
	}
}

func (e *Engine) CheckInterval() time.Duration {
	return e.checkInterval
}

// Update advances the state machine given the user's current idle duration and
// the elapsed time since the previous update. Using the measured elapsed value
// instead of the configured check interval keeps accumulation correct when a
// tick runs late (system stall, sleep resume) — the old fixed-interval drift.
//
// Elapsed is clamped to a multiple of the check interval at most; a tick that
// arrives after sleep therefore counts at most one interval rather than hours
// of suspend, which the caller handles via resume events.
func (e *Engine) Update(idle time.Duration, elapsed time.Duration) UpdateResult {
	if elapsed < 0 {
		elapsed = 0
	}
	if max := e.checkInterval; elapsed > max {
		elapsed = max
	}

	if idle >= e.idleReset {
		previous := e.accumulated
		e.accumulated = 0
		if previous > 0 {
			return UpdateResult{
				State:               StateIdleReset,
				PreviousAccumulated: previous,
				Idled:               elapsed,
			}
		}

		return UpdateResult{State: StateIdle, Idled: elapsed}
	}

	if idle >= e.pauseAfter {
		remaining := e.remindAfter - e.accumulated
		if remaining < 0 {
			remaining = 0
		}

		return UpdateResult{
			State:       StatePaused,
			Accumulated: e.accumulated,
			Remaining:   remaining,
			Idled:       elapsed,
		}
	}

	e.accumulated += elapsed
	if e.accumulated >= e.remindAfter {
		previous := e.accumulated
		e.accumulated = 0
		return UpdateResult{
			State:               StateReminderTriggered,
			PreviousAccumulated: previous,
			Worked:              elapsed,
		}
	}

	remaining := e.remindAfter - e.accumulated
	if remaining < 0 {
		remaining = 0
	}

	return UpdateResult{
		State:       StateActive,
		Accumulated: e.accumulated,
		Remaining:   remaining,
		Worked:      elapsed,
	}
}
