package restore

import (
	"errors"

	"github.com/ksj000625/seance/internal/index"
	"github.com/ksj000625/seance/internal/source"
)

// codexRestoreSupported is decided by the Task 0 measurement (docs/measurements.md).
//
//lint:ignore U1000 skeleton: used in Task 9
const codexRestoreSupported = false

// Errors returned by Restore.
var (
	ErrSourcePresent = errors.New("original session file still exists")
	ErrUnsupported   = errors.New("restore not supported for this harness")
)

// Result lists what Restore wrote and skipped.
type Result struct {
	Restored, Skipped []string
	ResumeLine        string
}

// CanRestore reports whether s is deleted at the source and its harness supports restore.
func CanRestore(s index.SessionRow) bool { panic("not implemented (Task 9)") }

// Restore copies a deleted session back to its original paths, skipping any path that already exists.
func Restore(db *index.DB, c source.Config, key string) (Result, error) {
	return Result{}, errors.New("not implemented (Task 9)")
}
