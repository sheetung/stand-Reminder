package stats

import (
	"fmt"

	"stand-reminder/internal/config"
)

// currentSchemaVersion is the PRAGMA user_version this build migrates to.
const currentSchemaVersion = 2

// migrate upgrades the database schema in place. Historical data is preserved:
// every step is additive (new tables, new columns with defaults).
func (s *Store) migrate() error {
	var version int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}

	if version > currentSchemaVersion {
		return fmt.Errorf("database schema version %d is newer than supported %d", version, currentSchemaVersion)
	}

	for v := version; v < currentSchemaVersion; v++ {
		if err := s.migrateStep(v); err != nil {
			return fmt.Errorf("migrate to version %d: %w", v+1, err)
		}
	}

	return nil
}

func (s *Store) migrateStep(from int) error {
	tx, err := s.db.Begin()
	if err != nil {
		return fmt.Errorf("begin migration: %w", err)
	}
	defer rollback(tx)

	switch from {
	case 0:
		statements := []string{
			`CREATE TABLE IF NOT EXISTS applications (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				app_key TEXT NOT NULL UNIQUE,
				name TEXT NOT NULL,
				executable_path TEXT NOT NULL DEFAULT '',
				package_id TEXT NOT NULL DEFAULT '',
				category TEXT NOT NULL DEFAULT '',
				created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
				updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
			);`,
			`CREATE TABLE IF NOT EXISTS application_sessions (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				application_id INTEGER NOT NULL,
				pid INTEGER NOT NULL DEFAULT 0,
				started_at TEXT NOT NULL,
				ended_at TEXT NOT NULL,
				duration_ms INTEGER NOT NULL,
				activity_type TEXT NOT NULL CHECK (activity_type IN (
					'foreground_interactive', 'foreground_passive', 'foreground_idle',
					'background_media', 'background_running'
				)),
				source TEXT NOT NULL DEFAULT 'win_event',
				confidence REAL NOT NULL DEFAULT 1.0,
				created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
				FOREIGN KEY (application_id) REFERENCES applications(id)
			);`,
			`CREATE INDEX IF NOT EXISTS idx_app_sessions_app_time ON application_sessions(application_id, started_at);`,
			`CREATE INDEX IF NOT EXISTS idx_app_sessions_time ON application_sessions(started_at, ended_at);`,
			`CREATE TABLE IF NOT EXISTS application_daily_summary (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				date TEXT NOT NULL,
				application_id INTEGER NOT NULL,
				foreground_seconds INTEGER NOT NULL DEFAULT 0,
				interactive_seconds INTEGER NOT NULL DEFAULT 0,
				passive_seconds INTEGER NOT NULL DEFAULT 0,
				background_media_seconds INTEGER NOT NULL DEFAULT 0,
				session_count INTEGER NOT NULL DEFAULT 0,
				UNIQUE (date, application_id),
				FOREIGN KEY (application_id) REFERENCES applications(id)
			);`,
			`CREATE TABLE IF NOT EXISTS app_meta (
				key TEXT PRIMARY KEY,
				value TEXT NOT NULL
			);`,
			// New settings columns; existing rows keep their values.
			`ALTER TABLE app_settings ADD COLUMN detection_mode TEXT NOT NULL DEFAULT 'smart';`,
			`ALTER TABLE app_settings ADD COLUMN idle_threshold_seconds INTEGER NOT NULL DEFAULT 60;`,
			`ALTER TABLE app_settings ADD COLUMN media_compensation INTEGER NOT NULL DEFAULT 1;`,
			`ALTER TABLE app_settings ADD COLUMN media_compensation_cap_minutes INTEGER NOT NULL DEFAULT 120;`,
			`ALTER TABLE app_settings ADD COLUMN app_tracking_enabled INTEGER NOT NULL DEFAULT 1;`,
			`ALTER TABLE app_settings ADD COLUMN audio_detection_enabled INTEGER NOT NULL DEFAULT 0;`,
			`ALTER TABLE app_settings ADD COLUMN excluded_apps TEXT NOT NULL DEFAULT '';`,
			`ALTER TABLE app_settings ADD COLUMN data_retention_days INTEGER NOT NULL DEFAULT 90;`,
			`ALTER TABLE app_settings ADD COLUMN record_window_titles INTEGER NOT NULL DEFAULT 0;`,
		}
		for _, stmt := range statements {
			if _, err := tx.Exec(stmt); err != nil {
				return err
			}
		}
	case 1:
		if _, err := tx.Exec(`ALTER TABLE app_settings ADD COLUMN theme TEXT NOT NULL DEFAULT 'system'`); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unknown migration step from version %d", from)
	}

	if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, from+1)); err != nil {
		return fmt.Errorf("bump schema version: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit migration: %w", err)
	}
	return nil
}

// loadExtendedSettings reads the new activity-tracking settings that live
// alongside the classic config row. Missing values fall back to defaults.
func (s *Store) loadExtendedSettings(cfg *config.Config) {
	var (
		detectionMode            string
		idleThreshold            int
		mediaCompensation        int
		mediaCompensationCapMins int
		appTracking              int
		audioDetection           int
		excludedApps             string
		retentionDays            int
		recordTitles             int
	)
	def := config.Default()
	row := s.db.QueryRow(`
		SELECT detection_mode, idle_threshold_seconds, media_compensation,
			media_compensation_cap_minutes, app_tracking_enabled,
			audio_detection_enabled, excluded_apps, data_retention_days,
			record_window_titles
		FROM app_settings WHERE id = 1
	`)
	err := row.Scan(&detectionMode, &idleThreshold, &mediaCompensation,
		&mediaCompensationCapMins, &appTracking, &audioDetection,
		&excludedApps, &retentionDays, &recordTitles)
	if err != nil {
		// Columns missing or row missing: defaults apply.
		cfg.DetectionMode = def.DetectionMode
		return
	}

	cfg.DetectionMode = config.NormalizeDetectionMode(detectionMode)
	cfg.IdleThresholdSeconds = idleThreshold
	cfg.MediaCompensation = mediaCompensation != 0
	cfg.MediaCompensationCapMinutes = mediaCompensationCapMins
	cfg.AppTrackingEnabled = appTracking != 0
	cfg.AudioDetectionEnabled = audioDetection != 0
	cfg.ExcludedApps = excludedApps
	cfg.DataRetentionDays = retentionDays
	cfg.RecordWindowTitles = recordTitles != 0
	_ = def
}
