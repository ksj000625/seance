// Package index manages the search index (state.db) built from backup files.
// Everything in it can be rebuilt from the backups (Reset + Update).
package index

import (
	"database/sql"
	"fmt"
	"net/url"

	_ "modernc.org/sqlite"
)

// DB is the state.db handle.
type DB struct{ *sql.DB }

// SessionRow is one row of the sessions table.
type SessionRow struct {
	Key, Harness, NativeID, ParentKey, Title, CWD string
	StartedAt, LastActivity, PrimaryBackup        string
	MissingSince                                  string
	SourcePresent                                 bool
}

// FileRow maps a backup file to the source path it was copied from.
type FileRow struct{ BackupPath, SourcePath string }

const schema = `
CREATE TABLE IF NOT EXISTS files (
  backup_path   TEXT PRIMARY KEY,
  harness       TEXT NOT NULL,
  source_path   TEXT NOT NULL,
  session_key   TEXT,
  parsed_size   INTEGER NOT NULL,
  parse_error   TEXT,
  fts_lo        INTEGER,           -- first and last fts rowid of this file's rows, NULL if none
  fts_hi        INTEGER
);
CREATE INDEX IF NOT EXISTS files_session_key ON files(session_key);
CREATE TABLE IF NOT EXISTS sessions (
  session_key   TEXT PRIMARY KEY,
  harness       TEXT NOT NULL,
  native_id     TEXT NOT NULL,
  parent_key    TEXT,
  title         TEXT NOT NULL,
  cwd           TEXT,
  started_at    TEXT,
  last_activity TEXT,
  primary_backup TEXT NOT NULL,
  source_present INTEGER NOT NULL,
  source_missing_since TEXT,
  history_mode  TEXT,
  response_items INTEGER
);
CREATE VIRTUAL TABLE IF NOT EXISTS fts USING fts5(
  text, session_key UNINDEXED, role UNINDEXED, backup_path UNINDEXED,
  tokenize = 'trigram'
);`

// Open opens or creates state.db and its schema.
func Open(path string) (*DB, error) {
	// URI form keeps spaces and '?' in the path intact. WAL plus busy_timeout lets a sync and a
	// reindex overlap by waiting; immediate transactions take the write lock up front, so a
	// read-then-write transaction never fails with SQLITE_BUSY halfway through.
	q := url.Values{"_pragma": {"busy_timeout(5000)", "journal_mode(WAL)"}, "_txlock": {"immediate"}}
	dsn := (&url.URL{Scheme: "file", Path: path, RawQuery: q.Encode()}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("create schema in %s: %w", path, err)
	}
	return &DB{db}, nil
}

// OpenReadOnly opens an existing state.db for reading only. Unlike Open it never creates the file or
// runs the schema, so a health check cannot change the index or wait on a sync's write lock (#40).
func OpenReadOnly(path string) (*DB, error) {
	q := url.Values{"mode": {"ro"}, "_pragma": {"busy_timeout(5000)"}}
	dsn := (&url.URL{Scheme: "file", Path: path, RawQuery: q.Encode()}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	return &DB{db}, nil
}

// Reset empties the files, sessions, and fts tables, then rewrites the database file, so the text of
// a session whose backups the user deleted does not linger in free pages or the WAL.
func (db *DB) Reset() error {
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("reset: %w", err)
	}
	defer tx.Rollback() // no-op after Commit
	for _, t := range []string{"files", "sessions", "fts"} {
		if _, err := tx.Exec("DELETE FROM " + t); err != nil {
			return fmt.Errorf("reset %s: %w", t, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("reset: %w", err)
	}
	// A failure from here on leaves the index empty until the next sync rebuilds it; no data is lost.
	if _, err := db.Exec("VACUUM"); err != nil {
		return fmt.Errorf("reset vacuum (the index refills at the next sync): %w", err)
	}
	// A reader (seance ui, an MCP call) blocks the checkpoint without an error: SQLite reports busy=1.
	var busy, logFrames, done int
	if err := db.QueryRow("PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logFrames, &done); err != nil {
		return fmt.Errorf("reset checkpoint: %w", err)
	}
	if busy != 0 {
		return fmt.Errorf("reset: another seance process is reading or syncing the index, so deleted text may remain in state.db-wal" +
			" (the index refills at the next sync); close seance ui and run seance reindex again")
	}
	return nil
}
