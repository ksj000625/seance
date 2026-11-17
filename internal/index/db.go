// Package index manages the search index (state.db) built from backup files.
// Everything in it can be rebuilt from the backups (Reset + Update).
package index

import (
	"database/sql"
	"errors"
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

// Open opens or creates state.db and its schema.
func Open(path string) (*DB, error) { return nil, errors.New("not implemented (Task 7)") }

// Reset empties the files, sessions, and fts tables.
func (db *DB) Reset() error { return errors.New("not implemented (Task 7)") }
