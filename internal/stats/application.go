//go:build windows

// Application usage persistence: app registry, session rows, daily summaries,
// and timeline queries. Batched writes keep SQLite traffic low: the tracker
// delivers sessions here and they are flushed every flushInterval.
package stats

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
)

// FlushInterval is how often pending application sessions are written.
// Exported so the app loop can flush on the same cadence.
const FlushInterval = 20 * time.Second

// AppRecord is one registered application.
type AppRecord struct {
	ID        int64
	AppKey    string
	Name      string
	ExePath   string
}

// AppUsage is per-application usage for one day.
type AppUsage struct {
	AppKey       string `json:"app_key"`
	Name         string `json:"name"`
	FrontSeconds int64  `json:"foreground_seconds"`
	InterSeconds int64  `json:"interactive_seconds"`
	PassSeconds  int64  `json:"passive_seconds"`
	Sessions     int    `json:"sessions"`
}

// AppStore persists application sessions. All writes go through the same
// mutex as the main Store because they share one SQLite connection.
type AppStore struct {
	mu        sync.Mutex
	store     *Store
	appIDs    map[string]int64
	pending   []pendingSession
	flushTimer *time.Timer
	now       func() time.Time
}

type pendingSession struct {
	appKey string
	name   string
	exe    string
	pid    uint32
	start  time.Time
	end    time.Time
	ms     int64
	typ    string
}

func NewAppStore(store *Store) *AppStore {
	a := &AppStore{store: store, appIDs: make(map[string]int64), now: time.Now}
	return a
}

// Record queues a session for the next flush. Non-blocking; queue growth is
// bounded by flushInterval and realistic switch rates.
func (a *AppStore) Record(appKey, name, exe string, pid uint32, start, end time.Time, sessionType string) {
	if appKey == "" || !end.After(start) {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.pending = append(a.pending, pendingSession{
		appKey: appKey, name: name, exe: exe, pid: pid,
		start: start, end: end,
		ms:     end.Sub(start).Milliseconds(),
		typ:    sessionType,
	})
}

// PendingCount returns how many sessions await flush (test use).
func (a *AppStore) PendingCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.pending)
}

// Flush writes all pending sessions inside one transaction.
func (a *AppStore) Flush() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.flushLocked()
}

func (a *AppStore) flushLocked() error {
	if len(a.pending) == 0 {
		return nil
	}
	batch := a.pending
	a.pending = nil

	store := a.store
	store.mu.Lock()
	defer store.mu.Unlock()

	tx, err := store.db.Begin()
	if err != nil {
		a.pending = append(a.pending, batch...) // retry next flush
		return fmt.Errorf("begin app flush: %w", err)
	}
	defer rollback(tx)

	for _, p := range batch {
		appID, err := a.ensureAppTx(tx, p.appKey, p.name, p.exe)
		if err != nil {
			return err
		}

		_, err = tx.Exec(`
			INSERT INTO application_sessions
				(application_id, pid, started_at, ended_at, duration_ms, activity_type, source)
			VALUES (?, ?, ?, ?, ?, ?, 'win_event')
		`, appID, p.pid, formatTime(p.start), formatTime(p.end), p.ms, p.typ)
		if err != nil {
			return fmt.Errorf("insert application session: %w", err)
		}

		if err := a.bumpDailySummaryTx(tx, p, appID); err != nil {
			return err
		}
	}

	if err := tx.Commit(); err != nil {
		a.pending = append(a.pending, batch...)
		return fmt.Errorf("commit app flush: %w", err)
	}
	return nil
}

// ensureAppTx returns the id of the application row, creating it if new.
func (a *AppStore) ensureAppTx(tx *sql.Tx, appKey, name, exe string) (int64, error) {
	if id, ok := a.appIDs[appKey]; ok {
		// Update the display name if we learned a better one.
		if name != "" {
			_, _ = tx.Exec(`UPDATE applications SET name = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ? AND name = ''`, name, id)
		}
		return id, nil
	}

	var id int64
	var existingName string
	err := tx.QueryRow(`SELECT id, name FROM applications WHERE app_key = ?`, appKey).Scan(&id, &existingName)
	if err == nil {
		a.appIDs[appKey] = id
		if name != "" && existingName == "" {
			_, _ = tx.Exec(`UPDATE applications SET name = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?`, name, id)
		}
		return id, nil
	}
	if err != sql.ErrNoRows {
		return 0, fmt.Errorf("lookup application: %w", err)
	}

	displayName := name
	if displayName == "" {
		displayName = appKey
	}
	res, err := tx.Exec(`
		INSERT INTO applications (app_key, name, executable_path)
		VALUES (?, ?, ?)
		ON CONFLICT(app_key) DO UPDATE SET updated_at = CURRENT_TIMESTAMP
	`, appKey, displayName, exe)
	if err != nil {
		return 0, fmt.Errorf("insert application: %w", err)
	}
	id, err = res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("application id: %w", err)
	}
	a.appIDs[appKey] = id
	return id, nil
}

// bumpDailySummaryTx accumulates the session into the per-day per-app summary.
func (a *AppStore) bumpDailySummaryTx(tx *sql.Tx, p pendingSession, appID int64) error {
	day := p.start.Format("2006-01-02")
	seconds := int64(p.ms / 1000)
	if seconds <= 0 {
		return nil
	}

	interactive, passive := int64(0), int64(0)
	front := seconds
	if p.typ == "foreground_interactive" {
		interactive = seconds
	} else if p.typ == "foreground_passive" {
		passive = seconds
	}

	_, err := tx.Exec(`
		INSERT INTO application_daily_summary
			(date, application_id, foreground_seconds, interactive_seconds, passive_seconds, background_media_seconds, session_count)
		VALUES (?, ?, ?, ?, ?, 0, 1)
		ON CONFLICT(date, application_id) DO UPDATE SET
			foreground_seconds = foreground_seconds + ?,
			interactive_seconds = interactive_seconds + ?,
			passive_seconds = passive_seconds + ?,
			session_count = session_count + 1
	`, day, appID, front, interactive, passive, front, interactive, passive)
	if err != nil {
		return fmt.Errorf("bump daily summary: %w", err)
	}
	return nil
}

// Usage returns per-application usage for the given day, sorted by
// foreground time descending.
func (a *AppStore) Usage(day string) ([]AppUsage, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	a.store.mu.Lock()
	defer a.store.mu.Unlock()

	rows, err := a.store.db.Query(`
		SELECT app.app_key, app.name,
			SUM(s.foreground_seconds), SUM(s.interactive_seconds),
			SUM(s.passive_seconds), SUM(s.session_count)
		FROM application_daily_summary s
		JOIN applications app ON app.id = s.application_id
		WHERE s.date = ?
		GROUP BY s.application_id
		ORDER BY SUM(s.foreground_seconds) DESC
	`, day)
	if err != nil {
		return nil, fmt.Errorf("query app usage: %w", err)
	}
	defer rows.Close()

	var out []AppUsage
	for rows.Next() {
		var u AppUsage
		if err := rows.Scan(&u.AppKey, &u.Name, &u.FrontSeconds, &u.InterSeconds, &u.PassSeconds, &u.Sessions); err != nil {
			return nil, fmt.Errorf("scan app usage: %w", err)
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// TimelineEntry is one line of the application activity timeline.
type TimelineEntry struct {
	Start  string `json:"start"`
	End    string `json:"end"`
	AppKey string `json:"app_key"`
	Name   string `json:"name"`
	Type   string `json:"type"`
}

// Timeline returns the day's application sessions merged for display,
// as local-time HH:MM strings.
func (a *AppStore) Timeline(day string, maxGap time.Duration) ([]TimelineEntry, error) {
	a.mu.Lock()
	defer a.mu.Unlock()

	a.store.mu.Lock()
	defer a.store.mu.Unlock()

	rows, err := a.store.db.Query(`
		SELECT s.started_at, s.ended_at, app.app_key, app.name, s.activity_type
		FROM application_sessions s
		JOIN applications app ON app.id = s.application_id
		WHERE s.started_at >= ? AND s.started_at < ?
		ORDER BY s.started_at ASC
	`, day+"T00:00:00", day+"T24:00:00")
	if err != nil {
		return nil, fmt.Errorf("query timeline: %w", err)
	}
	defer rows.Close()

	var entries []TimelineEntry
	for rows.Next() {
		var rawStart, rawEnd string
		var e TimelineEntry
		if err := rows.Scan(&rawStart, &rawEnd, &e.AppKey, &e.Name, &e.Type); err != nil {
			return nil, fmt.Errorf("scan timeline: %w", err)
		}
		start, err := parseTime(rawStart)
		if err != nil {
			continue
		}
		end, err := parseTime(rawEnd)
		if err != nil {
			continue
		}
		e.Start = start.Format("15:04")
		e.End = end.Format("15:04")
		entries = append(entries, e)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Merge adjacent same-app same-type entries within maxGap.
	merged := make([]TimelineEntry, 0, len(entries))
	for _, e := range entries {
		if len(merged) > 0 {
			last := &merged[len(merged)-1]
			if last.AppKey == e.AppKey && last.Type == e.Type && e.Start <= addMinutes(last.End, int(maxGap.Minutes())) {
				last.End = e.End
				continue
			}
		}
		merged = append(merged, e)
	}
	return merged, nil
}

func addMinutes(hhmm string, minutes int) string {
	const layout = "15:04"
	t, err := time.Parse(layout, hhmm)
	if err != nil {
		return hhmm
	}
	return t.Add(time.Duration(minutes) * time.Minute).Format(layout)
}

// Prune deletes application data older than the retention window.
func (a *AppStore) Prune(retentionDays int) error {
	if retentionDays <= 0 {
		return nil
	}
	cutoff := a.now().AddDate(0, 0, -retentionDays).Format("2006-01-02")

	a.mu.Lock()
	defer a.mu.Unlock()
	a.store.mu.Lock()
	defer a.store.mu.Unlock()

	if _, err := a.store.db.Exec(`
		DELETE FROM application_sessions WHERE started_at < ?
	`, cutoff + "T00:00:00"); err != nil {
		return fmt.Errorf("prune sessions: %w", err)
	}
	if _, err := a.store.db.Exec(`
		DELETE FROM application_daily_summary WHERE date < ?
	`, cutoff); err != nil {
		return fmt.Errorf("prune summaries: %w", err)
	}
	return nil
}

// OrphanedSession is a session left open by an abnormal exit, recovered
// from the app_meta heartbeat at startup.
type OrphanedSession struct {
	AppKey     string
	Name       string
	Exe        string
	PID        uint32
	Start      time.Time
	Heartbeat  time.Time // last witnessed activity; the session closes here
	SessionTyp string
}

// SaveOpenSession persists the currently-open session as a crash-recovery
// record. Called periodically from the tracker loop; an abnormal exit then
// loses at most the heartbeat interval.
func (a *AppStore) SaveOpenSession(s *OrphanedSession) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.store.mu.Lock()
	defer a.store.mu.Unlock()

	if s == nil {
		_, err := a.store.db.Exec(`DELETE FROM app_meta WHERE key = 'open_session'`)
		return err
	}

	payload, err := json.Marshal(map[string]any{
		"app_key":     s.AppKey,
		"name":        s.Name,
		"exe":         s.Exe,
		"pid":         s.PID,
		"start":       formatTime(s.Start),
		"heartbeat":   formatTime(s.Heartbeat),
		"session_typ": s.SessionTyp,
	})
	if err != nil {
		return fmt.Errorf("marshal open session: %w", err)
	}

	_, err = a.store.db.Exec(`
		INSERT INTO app_meta (key, value) VALUES ('open_session', ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value
	`, string(payload))
	if err != nil {
		return fmt.Errorf("save open session: %w", err)
	}
	return nil
}

// RecoverOpenSession reads and clears the crash-recovery record. The caller
// decides what to do with it; clearing happens first so a crash during
// recovery cannot double-count.
func (a *AppStore) RecoverOpenSession() (*OrphanedSession, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.store.mu.Lock()
	defer a.store.mu.Unlock()

	var payload string
	err := a.store.db.QueryRow(`SELECT value FROM app_meta WHERE key = 'open_session'`).Scan(&payload)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read open session: %w", err)
	}

	// Clear first: a crash mid-recovery then loses the record rather than
	// re-billing the same time on the next start.
	if _, err := a.store.db.Exec(`DELETE FROM app_meta WHERE key = 'open_session'`); err != nil {
		return nil, fmt.Errorf("clear open session: %w", err)
	}

	var data struct {
		AppKey     string `json:"app_key"`
		Name       string `json:"name"`
		Exe        string `json:"exe"`
		PID        uint32 `json:"pid"`
		Start      string `json:"start"`
		Heartbeat  string `json:"heartbeat"`
		SessionTyp string `json:"session_typ"`
	}
	if err := json.Unmarshal([]byte(payload), &data); err != nil {
		return nil, fmt.Errorf("parse open session: %w", err)
	}

	start, err := parseTime(data.Start)
	if err != nil {
		return nil, fmt.Errorf("parse open session start: %w", err)
	}
	heartbeat, err := parseTime(data.Heartbeat)
	if err != nil {
		return nil, fmt.Errorf("parse open session heartbeat: %w", err)
	}

	return &OrphanedSession{
		AppKey:     data.AppKey,
		Name:       data.Name,
		Exe:        data.Exe,
		PID:        data.PID,
		Start:      start,
		Heartbeat:  heartbeat,
		SessionTyp: data.SessionTyp,
	}, nil
}

// NormalizeExcludedApps splits the comma-separated exclusion setting.
func NormalizeExcludedApps(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ",") {
		part = strings.ToLower(strings.TrimSpace(part))
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}
