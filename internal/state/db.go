// Package state owns the local SQLite store used by the spogo daemon to record
// playback events and playback context.
package state

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	_ "modernc.org/sqlite" // CGO-free SQLite driver.
)

// Store is a SQLite-backed event log.
type Store struct {
	db   *sql.DB
	path string

	mu sync.Mutex
}

const schemaVersion = 1

var migrations = []string{
	`CREATE TABLE IF NOT EXISTS events (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		ts TEXT NOT NULL,
		profile TEXT NOT NULL,
		engine TEXT NOT NULL,
		event_type TEXT NOT NULL,
		source TEXT NOT NULL,
		device_id TEXT,
		device_name TEXT,
		track_uri TEXT,
		track_id TEXT,
		position_ms INTEGER,
		from_position_ms INTEGER,
		to_position_ms INTEGER,
		seek_distance_ms INTEGER,
		seek_abs_ms INTEGER,
		from_value TEXT,
		to_value TEXT,
		context_uri TEXT,
		context_type TEXT,
		context_name TEXT
	)`,
	`CREATE INDEX IF NOT EXISTS idx_events_ts ON events(ts)`,
	`CREATE INDEX IF NOT EXISTS idx_events_type_ts ON events(event_type, ts)`,
	`CREATE INDEX IF NOT EXISTS idx_events_track_ts ON events(track_uri, ts)`,
	`CREATE INDEX IF NOT EXISTS idx_events_profile_ts ON events(profile, ts)`,
	`CREATE TABLE IF NOT EXISTS playback_snapshots (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		ts TEXT NOT NULL,
		profile TEXT NOT NULL,
		is_playing INTEGER NOT NULL,
		shuffle INTEGER,
		repeat TEXT,
		volume_percent INTEGER,
		position_ms INTEGER,
		device_id TEXT,
		device_name TEXT,
		device_type TEXT,
		track_uri TEXT,
		track_id TEXT,
		context_uri TEXT,
		context_type TEXT,
		context_name TEXT
	)`,
	`CREATE INDEX IF NOT EXISTS idx_playback_snapshots_profile_ts ON playback_snapshots(profile, ts)`,
	`CREATE TABLE IF NOT EXISTS queue_context (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		ts TEXT NOT NULL,
		profile TEXT NOT NULL,
		source TEXT NOT NULL,
		context_uri TEXT,
		context_type TEXT,
		context_name TEXT,
		context_url TEXT,
		current_track_uri TEXT
	)`,
	`CREATE INDEX IF NOT EXISTS idx_queue_context_profile_ts ON queue_context(profile, ts)`,
	`CREATE INDEX IF NOT EXISTS idx_queue_context_uri_ts ON queue_context(context_uri, ts)`,
}

// Open creates or opens the database and applies migrations.
func Open(path string) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("empty database path")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	// One connection keeps pragmas and write transactions deterministic for a
	// single-user local daemon.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)
	pragmas := []string{
		"PRAGMA journal_mode=WAL",
		"PRAGMA synchronous=NORMAL",
		"PRAGMA busy_timeout=5000",
		"PRAGMA foreign_keys=ON",
	}
	for _, pragma := range pragmas {
		if _, err := db.Exec(pragma); err != nil {
			_ = db.Close()
			return nil, fmt.Errorf("%s: %w", pragma, err)
		}
	}
	store := &Store{db: db, path: path}
	if err := store.migrate(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return store, nil
}

// Close releases the database handle.
func (s *Store) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// DB exposes the underlying handle for ad-hoc queries and tests.
func (s *Store) DB() *sql.DB {
	if s == nil {
		return nil
	}
	return s.db
}

// Path returns the database file path.
func (s *Store) Path() string {
	if s == nil {
		return ""
	}
	return s.path
}

func (s *Store) migrate() error {
	var version int
	if err := s.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version > schemaVersion {
		return fmt.Errorf("database schema version %d is newer than supported %d", version, schemaVersion)
	}
	if version == schemaVersion {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	for _, stmt := range migrations {
		if _, err := tx.Exec(stmt); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("migrate: %w", err)
		}
	}
	if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", schemaVersion)); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}
