package index

import "errors"

type ListFilter struct {
	Project, Harness        string
	DeletedOnly, IncludeSub bool
}

type Hit struct {
	Session SessionRow
	Snippet string
}

var ErrNotFound = errors.New("session not found")

type AmbiguousError struct{ Candidates []SessionRow }

func (e *AmbiguousError) Error() string { return "ambiguous session prefix" }

func (db *DB) List(f ListFilter) ([]SessionRow, error) {
	return nil, errors.New("not implemented (Task 8)")
}
func (db *DB) Search(q string, limit int) ([]Hit, error) {
	return nil, errors.New("not implemented (Task 8)")
}
func (db *DB) Resolve(prefix string) (SessionRow, error) {
	return SessionRow{}, errors.New("not implemented (Task 8)")
}
func (db *DB) Session(key string) (SessionRow, error) {
	return SessionRow{}, errors.New("not implemented (Task 8)")
}
func (db *DB) Children(key string) ([]SessionRow, error) {
	return nil, errors.New("not implemented (Task 8)")
}
func (db *DB) Files(key string) ([]FileRow, error) {
	return nil, errors.New("not implemented (Task 8)")
}
