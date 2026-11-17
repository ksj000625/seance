package index

import "errors"

// ListFilter narrows List. Subagent sessions are excluded unless IncludeSub is set.
type ListFilter struct {
	Project, Harness        string
	DeletedOnly, IncludeSub bool
}

// Hit is one search result, grouped per session.
type Hit struct {
	Session SessionRow
	Snippet string
}

// ErrNotFound means no session matches.
var ErrNotFound = errors.New("session not found")

// AmbiguousError means a key prefix matches more than one session.
type AmbiguousError struct{ Candidates []SessionRow }

// Error implements error.
func (e *AmbiguousError) Error() string { return "ambiguous session prefix" }

// List returns sessions, most recent activity first.
func (db *DB) List(f ListFilter) ([]SessionRow, error) {
	return nil, errors.New("not implemented (Task 8)")
}

// Search runs a full-text query. Queries shorter than three runes fall back to LIKE.
func (db *DB) Search(q string, limit int) ([]Hit, error) {
	return nil, errors.New("not implemented (Task 8)")
}

// Resolve finds a session by native-id prefix (at least 8 characters).
func (db *DB) Resolve(prefix string) (SessionRow, error) {
	return SessionRow{}, errors.New("not implemented (Task 8)")
}

// Session returns the session with the given key.
func (db *DB) Session(key string) (SessionRow, error) {
	return SessionRow{}, errors.New("not implemented (Task 8)")
}

// Children returns the subagent sessions of key.
func (db *DB) Children(key string) ([]SessionRow, error) {
	return nil, errors.New("not implemented (Task 8)")
}

// Files returns the backup files that belong to key.
func (db *DB) Files(key string) ([]FileRow, error) {
	return nil, errors.New("not implemented (Task 8)")
}
