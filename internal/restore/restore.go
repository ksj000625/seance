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

var (
	ErrSourcePresent = errors.New("original session file still exists")
	ErrUnsupported   = errors.New("restore not supported for this harness")
)

type Result struct {
	Restored, Skipped []string
	ResumeLine        string
}

func CanRestore(s index.SessionRow) bool { panic("not implemented (Task 9)") }

func Restore(db *index.DB, c source.Config, key string) (Result, error) {
	return Result{}, errors.New("not implemented (Task 9)")
}
