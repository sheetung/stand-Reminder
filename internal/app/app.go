package app

import (
	"log"
	"strings"
	"sync"
	"time"

	"stand-reminder/internal/activity"
	"stand-reminder/internal/config"
	"stand-reminder/internal/notify"
	"stand-reminder/internal/reminder"
	"stand-reminder/internal/stats"
	"stand-reminder/internal/tracker"
	"stand-reminder/internal/version"
)

const (
	statusManualPaused = "manual_paused"
	statusBreakMode    = "break_mode"
	breakDuration      = 10 * time.Minute
	snoozeDuration     = 5 * time.Minute
	autoPauseThreshold = 60 * time.Second
)

type Snapshot struct {
	Version                     string `json:"version"`
	HasUpdate                   bool   `json:"has_update"`
	LatestVersion               string `json:"latest_version"`
	ReleaseURL                  string `json:"release_url"`
	Status                      string `json:"status"`
	IdleSeconds                 int64  `json:"idle_seconds"`
	IdleAccumulatedSeconds      int64  `json:"idle_accumulated_seconds"`
	AccumulatedSeconds          int64  `json:"accumulated_seconds"`
	RemainingSeconds            int64  `json:"remaining_seconds"`
	RemindAfterMinutes          int    `json:"remind_after_minutes"`
	IdleResetMinutes            int    `json:"idle_reset_minutes"`
	CheckIntervalSeconds        int    `json:"check_interval_seconds"`
	DetectionMode               string `json:"detection_mode"`
	IdleThresholdSeconds        int    `json:"idle_threshold_seconds"`
	MediaCompensation           bool   `json:"media_compensation"`
	MediaCompensationCapMinutes int    `json:"media_compensation_cap_minutes"`
	AppTrackingEnabled          bool   `json:"app_tracking_enabled"`
	AudioDetectionEnabled       bool   `json:"audio_detection_enabled"`
	ExcludedApps                string `json:"excluded_apps"`
	DataRetentionDays           int    `json:"data_retention_days"`
	RecordWindowTitles          bool   `json:"record_window_titles"`
	NotificationTitle           string `json:"notification_title"`
	NotificationMessage         string `json:"notification_message"`
	Theme                       string `json:"theme"`
	NotificationError           string `json:"notification_error"`
	Locale                      string `json:"locale"`
	Paused                      bool   `json:"paused"`
	OnBreak                     bool   `json:"on_break"`
	BreakEndsAt                 string `json:"break_ends_at"`
	UpdatedAt                   string `json:"updated_at"`
}

type App struct {
	mu         sync.RWMutex
	cfg        config.Config
	detector   activity.Detector
	notifier   *notify.WindowsNotifier
	store      *stats.Store
	appStore   *stats.AppStore
	engine     *reminder.Engine
	fusion     *activity.Fusion
	tracker    *tracker.Tracker
	pump       *activity.Pump
	events     <-chan activity.Event
	locale     string
	state      Snapshot
	paused     bool
	breakUntil time.Time
	updateInfo version.UpdateInfo // Latest version information

	// Multi-source activity state, updated by the pump and the poll loop.
	snapshotMu  sync.Mutex
	fg          activity.ForegroundInfo
	fgAt        time.Time
	screenOn    bool
	screenKnown bool
	sysSleep    bool
	sysLocked   bool
}

func New(dbPath string, currentVersion string) (*App, error) {
	store, cfg, err := stats.Open(dbPath)
	if err != nil {
		return nil, err
	}

	locale, err := store.LoadLocale()
	if err != nil {
		return nil, err
	}

	n := notify.NewWindowsNotifier()
	n.SetLocale(locale)

	// Apply localized default notification text for zh-CN
	if locale == "zh-CN" {
		def := config.Default()
		if cfg.NotificationTitle == def.NotificationTitle && cfg.NotificationMessage == def.NotificationMessage {
			cfg.NotificationTitle = "久坐提醒"
			cfg.NotificationMessage = "你已经坐了一段时间了，起来活动一下吧。"
			if err := store.SaveConfig(cfg); err != nil {
				return nil, err
			}
		}
	}

	app := &App{
		cfg:      cfg,
		detector: activity.NewDetector(),
		notifier: &n,
		store:    store,
		locale:   locale,
	}
	app.rebuildLocked(cfg)
	app.resetStateLocked(string(reminder.StateIdle))
	app.initActivityTracking()

	// Initialize version info (async check for updates)
	go func() {
		updateInfo := version.CheckUpdate(currentVersion)
		app.mu.Lock()
		app.updateInfo = updateInfo
		app.state.Version = currentVersion
		app.state.HasUpdate = updateInfo.HasUpdate
		app.state.LatestVersion = updateInfo.LatestVersion
		app.state.ReleaseURL = updateInfo.ReleaseURL
		app.mu.Unlock()
	}()

	return app, nil
}

// initActivityTracking starts the Windows event pump and the application
// tracker. Failures degrade to the classic input-only behavior.
func (a *App) initActivityTracking() {
	a.appStore = stats.NewAppStore(a.store)
	a.tracker = tracker.NewTracker(func(sessions []tracker.Session) {
		for _, s := range sessions {
			for _, part := range tracker.SplitAcrossDays(s) {
				a.appStore.Record(s.AppKey, s.Name, s.ExePath, s.PID, part.Start, part.End, string(part.Type))
			}
		}
	})
	a.tracker.SetExcludedApps(stats.NormalizeExcludedApps(a.cfg.ExcludedApps))

	fusionCfg := activity.FusionConfig{
		IdleThreshold:        time.Duration(a.cfg.IdleThresholdSeconds) * time.Second,
		MediaCompensation:    a.cfg.MediaCompensation,
		MediaCompensationCap: time.Duration(a.cfg.MediaCompensationCapMinutes) * time.Minute,
	}
	a.fusion = activity.NewFusion(fusionCfg)

	// Close any session left open by an abnormal exit before the pump and
	// the poll loop can open new ones.
	a.recoverOrphanedSession()

	pump, err := activity.StartPump(64)
	if err != nil {
		log.Printf("activity pump unavailable, falling back to polling only: %v", err)
		a.pump = nil
		a.events = nil
		return
	}
	a.pump = pump
	a.events = pump.Events()
}

// consumeEvents processes pump events until stopped. Runs on its own
// goroutine; the poll loop reads the resulting state through snapshotMu.
func (a *App) consumeEvents() {
	if a.events == nil {
		return
	}
	for ev := range a.events {
		a.snapshotMu.Lock()
		switch ev.Kind {
		case activity.KindForeground:
			a.fg = ev.Foreground
			a.fgAt = time.Unix(0, ev.At)
			if a.tracker != nil && a.cfg.AppTrackingEnabled {
				a.tracker.OnForeground(ev.Foreground, a.fgAt, a.lastInputTime())
			}
		case activity.KindSuspend:
			a.sysSleep = true
			if a.tracker != nil {
				a.tracker.OnSystemEvent(time.Unix(0, ev.At))
			}
		case activity.KindResume:
			a.sysSleep = false
			// Re-detect the foreground after waking; no event fires on its own.
			if info, ok := activity.ReadForeground(); ok {
				a.fg = info
				a.fgAt = time.Unix(0, ev.At)
			}
		case activity.KindLock, activity.KindLogoff:
			a.sysLocked = ev.Kind == activity.KindLock
			if a.tracker != nil {
				a.tracker.OnSystemEvent(time.Unix(0, ev.At))
			}
		case activity.KindUnlock:
			a.sysLocked = false
		case activity.KindMonitor:
			a.screenKnown = true
			a.screenOn = ev.PowerSetting == activity.MonitorOn
		case activity.KindEndSession:
			if a.tracker != nil {
				a.tracker.OnSystemEvent(time.Unix(0, ev.At))
				a.flushAppStore()
			}
		}
		a.snapshotMu.Unlock()
	}
}

// lastInputTime reconstructs the wall-clock time of the last input from the
// current idle duration. Best effort: failures read as "now".
func (a *App) lastInputTime() time.Time {
	idle, err := a.detector.IdleDuration()
	if err != nil {
		return time.Now()
	}
	return time.Now().Add(-idle)
}

// flushAppStore writes pending application sessions to SQLite.
func (a *App) flushAppStore() {
	if a.appStore == nil {
		return
	}
	if err := a.appStore.Flush(); err != nil {
		log.Printf("app store flush: %v", err)
	}
}

// saveHeartbeat persists the tracker's open session for crash recovery.
func (a *App) saveHeartbeat() {
	open := a.tracker.OpenSession()
	if open == nil {
		_ = a.appStore.SaveOpenSession(nil) // nothing open: clear any record
		return
	}
	_ = a.appStore.SaveOpenSession(&stats.OrphanedSession{
		AppKey:     open.AppKey,
		Name:       open.Name,
		Exe:        open.Exe,
		PID:        open.PID,
		Start:      open.Start,
		Heartbeat:  time.Now(),
		SessionTyp: string(open.Type),
	})
}

// recoverOrphanedSession closes a session left open by an abnormal exit at
// its last heartbeat, so suspend/crash time is never billed. Called once
// at startup, before any new session can open.
func (a *App) recoverOrphanedSession() {
	if a.appStore == nil {
		return
	}
	orphan, err := a.appStore.RecoverOpenSession()
	if err != nil {
		log.Printf("open session recovery: %v", err)
		return
	}
	if orphan == nil {
		return
	}

	// Sanity: a corrupt or absurd heartbeat closes at the start instead.
	end := orphan.Heartbeat
	if !end.After(orphan.Start) || end.Sub(orphan.Start) > 24*time.Hour {
		end = orphan.Start
	}

	typ := orphan.SessionTyp
	if typ == "" {
		typ = string(tracker.TypeForegroundInteractive)
	}

	log.Printf("recovering orphaned session: app=%s start=%s heartbeat=%s",
		orphan.AppKey, orphan.Start.Format("15:04:05"), end.Format("15:04:05"))
	a.appStore.Record(orphan.AppKey, orphan.Name, orphan.Exe, orphan.PID,
		orphan.Start, end, typ)
	_ = a.appStore.Flush()
}

// fusionIdle is the input-silence threshold at which audio evidence starts
// being consulted.
func fusionIdle(cfg config.Config) time.Duration {
	if cfg.IdleThresholdSeconds > 0 {
		return time.Duration(cfg.IdleThresholdSeconds) * time.Second
	}
	return time.Duration(config.Default().IdleThresholdSeconds) * time.Second
}

// mergeConfigDefaults fills unset (zero) fields of incoming with the
// current values. The classic settings always arrive explicitly; the
// activity-tracking settings are new and older clients omit them.
func mergeConfigDefaults(current, incoming config.Config) config.Config {
	if incoming.Theme == "" {
		incoming.Theme = current.Theme
	}
	if incoming.DetectionMode == "" {
		incoming.DetectionMode = current.DetectionMode
	}
	if incoming.IdleThresholdSeconds == 0 {
		incoming.IdleThresholdSeconds = current.IdleThresholdSeconds
	}
	if incoming.MediaCompensationCapMinutes == 0 {
		incoming.MediaCompensationCapMinutes = current.MediaCompensationCapMinutes
	}
	if incoming.DataRetentionDays == 0 {
		incoming.DataRetentionDays = current.DataRetentionDays
	}
	if incoming.ExcludedApps == "" {
		incoming.ExcludedApps = current.ExcludedApps
	}
	return incoming
}

// baseName lower-cases an executable path's base name into an app key.
func baseName(path string) string {
	for i := len(path) - 1; i >= 0; i-- {
		if path[i] == '\\' || path[i] == '/' {
			return strings.ToLower(path[i+1:])
		}
	}
	return strings.ToLower(path)
}

func (a *App) SetControlCenterURL(url string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.notifier.SetOpenURL(url)
}

func (a *App) Stats(rangeKey string) (stats.Summary, error) {
	return a.store.Summary(rangeKey, time.Now())
}

// AppUsage returns per-application usage for today, sorted by foreground
// time. Empty when tracking has never been enabled.
func (a *App) AppUsage() ([]stats.AppUsage, error) {
	if a.appStore == nil {
		return nil, nil
	}
	return a.appStore.Usage(time.Now().Format("2006-01-02"))
}

// AppTimeline returns today's merged application activity timeline.
func (a *App) AppTimeline() ([]stats.TimelineEntry, error) {
	if a.appStore == nil {
		return nil, nil
	}
	return a.appStore.Timeline(time.Now().Format("2006-01-02"), tracker.NoiseFloor)
}

func (a *App) Shutdown() {
	log.Println("app shutting down...")
	// Close and deliver the open application session, then stop the pump.
	if a.tracker != nil {
		a.tracker.Flush(time.Now())
	}
	a.flushAppStore()
	if a.appStore != nil {
		// Clean exit: no session left open, so clear the crash record.
		_ = a.appStore.SaveOpenSession(nil)
	}
	if a.pump != nil {
		a.pump.Stop()
	}
	if err := a.store.Close(); err != nil {
		log.Printf("store close: %v", err)
	}
}

func (a *App) Run() {
	var lastTick time.Time
	var lastFlush time.Time
	var lastPrune time.Time
	var lastHeartbeat time.Time
	for {
		now := time.Now()
		a.mu.Lock()
		interval := time.Duration(a.cfg.CheckIntervalSeconds) * time.Second
		// Snapshot the engine under the lock and call it outside: taking the
		// lock around Update would serialize with Pause/UpdateConfig, and
		// using the field directly after unlocking would race a rebuild.
		engine := a.engine
		cfg := a.cfg
		paused := a.paused
		breakUntil := a.breakUntil
		// Measured time since the previous tick keeps accumulation honest when
		// ticks run late; a gap larger than one interval (sleep, stall) counts
		// at most one interval — suspend time is handled by resume events.
		elapsed := interval
		if !lastTick.IsZero() {
			if since := now.Sub(lastTick); since > 0 && since < interval {
				elapsed = since
			} else if since >= interval {
				elapsed = interval
			}
		}
		lastTick = now
		a.mu.Unlock()

		// Batched persistence of application sessions, independent of the
		// reminder loop's pauses and breaks.
		if lastFlush.IsZero() {
			lastFlush = now
		} else if now.Sub(lastFlush) >= stats.FlushInterval {
			lastFlush = now
			a.flushAppStore()
		}

		// Retention pruning runs at most once a day; the data-retention
		// setting is read from the live config each pass.
		if now.Sub(lastPrune) >= 24*time.Hour {
			lastPrune = now
			a.mu.RLock()
			retention := a.cfg.DataRetentionDays
			a.mu.RUnlock()
			if retention > 0 && a.appStore != nil {
				if err := a.appStore.Prune(retention); err != nil {
					log.Printf("app store prune: %v", err)
				}
			}
		}

		// Crash-recovery heartbeat: persist the open session so an abnormal
		// exit loses at most one heartbeat interval. Cheap — one upsert.
		if a.tracker != nil && a.appStore != nil && now.Sub(lastHeartbeat) >= 30*time.Second {
			lastHeartbeat = now
			a.saveHeartbeat()
		}

		if !breakUntil.IsZero() {
			// The lock was released after the snapshot above, so take it again
			// before touching the state; the branches below end the tick by
			// unlocking, and a second unlock would panic.
			a.mu.Lock()
			if now.Before(breakUntil) {
				a.state.Status = statusBreakMode
				a.state.Paused = false
				a.state.OnBreak = true
				a.state.BreakEndsAt = breakUntil.Format(time.RFC3339)
				a.state.UpdatedAt = now.Format(time.RFC3339)
				a.mu.Unlock()
				if err := a.store.AddDuration(now, stats.CategoryBreak, interval); err != nil {
					log.Printf("failed to update break stats: %v", err)
				}
				time.Sleep(interval)
				continue
			}

			a.breakUntil = time.Time{}
			a.paused = true
			a.rebuildLocked(cfg)
			a.resetStateLocked(statusManualPaused)
			a.mu.Unlock()
			time.Sleep(interval)
			continue
		}

		if paused {
			a.mu.Lock()
			a.state.Status = statusManualPaused
			a.state.Paused = true
			a.state.OnBreak = false
			a.state.BreakEndsAt = ""
			a.state.UpdatedAt = now.Format(time.RFC3339)
			a.mu.Unlock()
			if err := a.store.AddDuration(now, stats.CategoryPaused, interval); err != nil {
				log.Printf("failed to update paused stats: %v", err)
			}
			time.Sleep(interval)
			continue
		}

		idle, err := a.detector.IdleDuration()
		if err != nil {
			log.Printf("failed to read input state: %v", err)
			time.Sleep(interval)
			continue
		}

		// Multi-source fusion: combine input idle with pump state and the
		// foreground application. Pump failures degrade gracefully — the
		// snapshot then reflects input-only evidence.
		a.snapshotMu.Lock()
		snap := activity.ActivitySnapshot{
			Timestamp:       now,
			IdleDuration:    idle,
			InputValid:      true,
			ForegroundApp:   a.fg.AppKey(),
			ForegroundPID:   a.fg.PID,
			ForegroundHWND:  a.fg.HWND,
			ExecutablePath:  a.fg.Executable,
			WindowTitle:     a.fg.Title,
			WindowMinimized: a.fg.Minimized,
			ScreenOn:        !a.screenKnown || a.screenOn,
			ScreenKnown:     a.screenKnown,
			SessionLocked:   a.sysLocked,
			SystemSleep:     a.sysSleep,
		}
		state := a.fusion.Classify(snap, now)
		a.snapshotMu.Unlock()

		// Optional audio source: an active render session of the foreground
		// app is the passive-use evidence for video/calls/games. Queried only
		// when input has gone quiet and media compensation is on, so an
		// ordinary active stretch never pays for the COM walk.
		if cfg.AudioDetectionEnabled && cfg.MediaCompensation && idle >= fusionIdle(cfg) {
			audio := activity.ReadAudioActivity()
			if audio.Active {
				a.snapshotMu.Lock()
				snap.AudioActive = true
				snap.MediaPlaying = true
				if audio.SourceExe != "" {
					snap.MediaApp = baseName(audio.SourceExe)
				}
				state = a.fusion.Classify(snap, now)
				a.snapshotMu.Unlock()
			}
		}

		// Poll fallback: when no pump is running, re-read the foreground
		// window each tick so app tracking still works.
		if a.pump == nil && cfg.AppTrackingEnabled && !a.sysSleep && !a.sysLocked {
			if info, ok := activity.ReadForeground(); ok && info.AppKey() != "" {
				a.snapshotMu.Lock()
				if info.AppKey() != a.fg.AppKey() || a.fg.HWND == 0 {
					a.fg = info
					a.fgAt = now
					a.tracker.OnForeground(info, now, now.Add(-idle))
				}
				a.snapshotMu.Unlock()
			}
		}

		// Feed the tracker the current state each tick; it decides when a
		// session ends (lock, suspend, away) and reclassifies (passive use).
		if a.tracker != nil && cfg.AppTrackingEnabled {
			a.tracker.OnTick(state, now, now.Add(-idle))
		}

		// The detection mode turns the fused snapshot into engine input:
		// classic passes raw input idle through, smart lets passive use
		// cover silence, lenient counts any witnessed session.
		mode := reminder.NormalizeMode(cfg.DetectionMode)
		presence := reminder.DetectPresence(mode, snap, state, fusionIdle(cfg))
		result := engine.Update(presence.EffectiveIdle, elapsed)
		if presence.Present {
			// Present-but-idle: the engine saw a pause threshold but the
			// fused evidence says the user is still here. Keep accumulating
			// by treating the tick as active work.
			result = engine.Update(0, elapsed)
		}

		a.mu.Lock()
		a.state.Status = string(result.State)
		a.state.Paused = false
		a.state.OnBreak = false
		a.state.BreakEndsAt = ""
		a.state.IdleSeconds = int64(idle / time.Second)
		a.state.AccumulatedSeconds = int64(result.Accumulated / time.Second)
		if result.State == reminder.StateIdle || result.State == reminder.StateIdleReset {
			a.state.IdleAccumulatedSeconds += int64(elapsed / time.Second)
		}
		a.state.RemainingSeconds = int64(result.Remaining / time.Second)
		a.state.UpdatedAt = now.Format(time.RFC3339)
		if result.State == reminder.StateIdleReset || result.State == reminder.StateReminderTriggered {
			a.state.AccumulatedSeconds = 0
			a.state.RemainingSeconds = int64(time.Duration(cfg.RemindAfterMinutes) * time.Minute / time.Second)
		}
		a.mu.Unlock()

		// Statistics follow the engine's attribution rather than the state
		// name alone: reminder-triggered stretches count as work, and idle
		// reset stretches count as idle.
		if result.Worked > 0 {
			if err := a.store.AddDuration(now, stats.CategoryWork, result.Worked); err != nil {
				log.Printf("failed to update active stats: %v", err)
			}
		}
		if result.Idled > 0 {
			if err := a.store.AddDuration(now, stats.CategoryIdle, result.Idled); err != nil {
				log.Printf("failed to update idle stats: %v", err)
			}
		}

		switch result.State {
		case reminder.StateReminderTriggered:
			log.Printf("reminder triggered: active_duration=%s", result.PreviousAccumulated.Round(time.Second))
			if err := a.store.AddReminder(now); err != nil {
				log.Printf("failed to update reminder stats: %v", err)
			}
			if err := a.notifier.Notify(cfg.NotificationTitle, cfg.NotificationMessage); err != nil {
				log.Printf("failed to send notification: %v", err)
				a.mu.Lock()
				a.state.NotificationError = err.Error()
				a.mu.Unlock()
			} else {
				a.mu.Lock()
				a.state.NotificationError = ""
				a.mu.Unlock()
			}
		case reminder.StateIdleReset:
			log.Printf("idle reset: idle=%s previous_accumulated=%s", idle.Round(time.Second), result.PreviousAccumulated.Round(time.Second))
			if err := a.store.AddIdleReset(now); err != nil {
				log.Printf("failed to update idle reset stats: %v", err)
			}
		}

		time.Sleep(interval)
	}
}

func (a *App) Locale() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.locale
}

func (a *App) Snapshot() Snapshot {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.state
}

func (a *App) SetLocale(locale string) error {
	if err := a.store.SaveLocale(locale); err != nil {
		return err
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	prevLocale := a.locale
	if locale == "en" || locale == "en-US" {
		a.locale = "en-US"
	} else {
		a.locale = "zh-CN"
	}

	// Update notification defaults when locale changes and text hasn't been customized
	if prevLocale != a.locale {
		enDef := "You've been active for a while. Time to stand up and stretch."
		zhDef := "你已经坐了一段时间了，起来活动一下吧。"
		enTitle := "Stand Reminder"
		zhTitle := "久坐提醒"

		if a.locale == "zh-CN" && a.state.NotificationTitle == enTitle && a.state.NotificationMessage == enDef {
			a.cfg.NotificationTitle = zhTitle
			a.cfg.NotificationMessage = zhDef
		} else if a.locale == "en-US" && a.state.NotificationTitle == zhTitle && a.state.NotificationMessage == zhDef {
			a.cfg.NotificationTitle = enTitle
			a.cfg.NotificationMessage = enDef
		}
		if err := a.store.SaveConfig(a.cfg); err != nil {
			return err
		}
		a.rebuildLocked(a.cfg)
	}

	a.state.Locale = a.locale
	a.notifier.SetLocale(a.locale)
	return nil
}

func (a *App) UpdateConfig(cfg config.Config) error {
	if err := cfg.Validate(); err != nil {
		return err
	}

	// Merge with the stored config so fields a client omits (zero values)
	// keep their current setting instead of resetting to defaults. Old
	// frontends and deeplink callers send only the classic five fields.
	a.mu.RLock()
	current := a.cfg
	a.mu.RUnlock()
	cfg = mergeConfigDefaults(current, cfg)

	if err := a.store.SaveConfig(cfg); err != nil {
		return err
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	a.cfg = cfg
	a.paused = false
	a.breakUntil = time.Time{}
	a.rebuildLocked(cfg)
	a.resetStateLocked(string(reminder.StateIdle))

	// Keep the fusion thresholds and tracker in step with the new settings.
	if a.fusion != nil {
		a.fusion.SetConfig(activity.FusionConfig{
			IdleThreshold:        time.Duration(cfg.IdleThresholdSeconds) * time.Second,
			MediaCompensation:    cfg.MediaCompensation,
			MediaCompensationCap: time.Duration(cfg.MediaCompensationCapMinutes) * time.Minute,
		})
	}
	if a.tracker != nil {
		a.tracker.SetExcludedApps(stats.NormalizeExcludedApps(cfg.ExcludedApps))
		a.tracker.SetTracking(cfg.AppTrackingEnabled)
	}

	log.Printf("config updated: remind_after=%dm idle_reset=%dm check_interval=%ds detection_mode=%s", cfg.RemindAfterMinutes, cfg.IdleResetMinutes, cfg.CheckIntervalSeconds, cfg.DetectionMode)
	return nil
}

func (a *App) TestNotification() error {
	a.mu.RLock()
	cfg := a.cfg
	a.mu.RUnlock()
	err := a.notifier.Notify(cfg.NotificationTitle, cfg.NotificationMessage)
	if err != nil {
		a.mu.Lock()
		a.state.NotificationError = err.Error()
		a.mu.Unlock()
	} else {
		a.mu.Lock()
		a.state.NotificationError = ""
		a.mu.Unlock()
	}
	return err
}

func (a *App) EnsureNotificationShortcut() error {
	return a.notifier.EnsureShortcut()
}

func (a *App) NotifyStarted() error {
	err := a.notifier.Notify(
		"Stand Reminder Started",
		"Running in the system tray. Click the tray icon to open Control Center.",
	)
	if err != nil {
		a.mu.Lock()
		a.state.NotificationError = err.Error()
		a.mu.Unlock()
	}
	return err
}

func (a *App) Pause() Snapshot {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.paused = true
	a.breakUntil = time.Time{}
	a.state.Paused = true
	a.state.OnBreak = false
	a.state.BreakEndsAt = ""
	a.state.Status = statusManualPaused
	a.state.UpdatedAt = time.Now().Format(time.RFC3339)
	return a.state
}

func (a *App) Resume() Snapshot {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.paused = false
	a.breakUntil = time.Time{}
	a.rebuildLocked(a.cfg)
	a.resetStateLocked(string(reminder.StateIdle))
	return a.state
}

func (a *App) Snooze() Snapshot {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	a.paused = false
	a.breakUntil = now.Add(snoozeDuration)
	a.rebuildLocked(a.cfg)
	a.state.Status = statusBreakMode
	a.state.Paused = false
	a.state.OnBreak = true
	a.state.BreakEndsAt = a.breakUntil.Format(time.RFC3339)
	a.state.IdleSeconds = 0
	a.state.IdleAccumulatedSeconds = 0
	a.state.AccumulatedSeconds = 0
	a.state.RemainingSeconds = int64(time.Duration(a.cfg.RemindAfterMinutes) * time.Minute / time.Second)
	a.state.UpdatedAt = now.Format(time.RFC3339)
	return a.state
}

func (a *App) StartBreak() Snapshot {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	a.paused = false
	a.breakUntil = now.Add(breakDuration)
	a.rebuildLocked(a.cfg)
	a.state.Status = statusBreakMode
	a.state.Paused = false
	a.state.OnBreak = true
	a.state.BreakEndsAt = a.breakUntil.Format(time.RFC3339)
	a.state.IdleSeconds = 0
	a.state.IdleAccumulatedSeconds = 0
	a.state.AccumulatedSeconds = 0
	a.state.RemainingSeconds = int64(time.Duration(a.cfg.RemindAfterMinutes) * time.Minute / time.Second)
	a.state.UpdatedAt = now.Format(time.RFC3339)
	if err := a.store.AddBreakEvent(now); err != nil {
		log.Printf("failed to update break stats: %v", err)
	}
	return a.state
}

func (a *App) resetStateLocked(status string) {
	a.state.Status = status
	a.state.Paused = a.paused
	a.state.OnBreak = false
	a.state.BreakEndsAt = ""
	a.state.IdleSeconds = 0
	a.state.IdleAccumulatedSeconds = 0
	a.state.AccumulatedSeconds = 0
	a.state.RemainingSeconds = int64(time.Duration(a.cfg.RemindAfterMinutes) * time.Minute / time.Second)
	a.state.Locale = a.locale
	a.notifier.SetLocale(a.locale)
	a.state.UpdatedAt = time.Now().Format(time.RFC3339)
}

func (a *App) rebuildLocked(cfg config.Config) {
	a.engine = reminder.NewEngine(reminder.Config{
		RemindAfter:   time.Duration(cfg.RemindAfterMinutes) * time.Minute,
		IdleReset:     time.Duration(cfg.IdleResetMinutes) * time.Minute,
		PauseAfter:    autoPauseThreshold,
		CheckInterval: time.Duration(cfg.CheckIntervalSeconds) * time.Second,
	})
	a.state.RemindAfterMinutes = cfg.RemindAfterMinutes
	a.state.IdleResetMinutes = cfg.IdleResetMinutes
	a.state.CheckIntervalSeconds = cfg.CheckIntervalSeconds
	a.state.DetectionMode = cfg.DetectionMode
	a.state.IdleThresholdSeconds = cfg.IdleThresholdSeconds
	a.state.MediaCompensation = cfg.MediaCompensation
	a.state.MediaCompensationCapMinutes = cfg.MediaCompensationCapMinutes
	a.state.AppTrackingEnabled = cfg.AppTrackingEnabled
	a.state.AudioDetectionEnabled = cfg.AudioDetectionEnabled
	a.state.ExcludedApps = cfg.ExcludedApps
	a.state.DataRetentionDays = cfg.DataRetentionDays
	a.state.RecordWindowTitles = cfg.RecordWindowTitles
	a.state.NotificationTitle = cfg.NotificationTitle
	a.state.NotificationMessage = cfg.NotificationMessage
	a.state.Theme = config.NormalizeTheme(cfg.Theme)
	a.state.Locale = a.locale
	a.notifier.SetLocale(a.locale)
}

// ConsumeEvents starts the pump-event consumer goroutine. Public because
// main.go runs it alongside Run.
func (a *App) ConsumeEvents() {
	a.consumeEvents()
}
