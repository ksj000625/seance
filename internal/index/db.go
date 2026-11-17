// Package index manages the search index (state.db) built from backup files.
// Everything in it can be rebuilt from the backups (Reset + Update).
package index

import (
	"database/sql"
	"errors"
)

type DB struct{ *sql.DB }

type SessionRow struct {
	Key, Harness, NativeID, ParentKey, Title, CWD string
	StartedAt, LastActivity, PrimaryBackup        string
	MissingSince                                  string
	SourcePresent                                 bool
}

type FileRow struct{ BackupPath, SourcePath string }

func Open(path string) (*DB, error) { return nil, errors.New("not implemented (Task 7)") }
func (db *DB) Reset() error         { return errors.New("not implemented (Task 7)") }
