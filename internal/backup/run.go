package backup

import (
	"errors"
	"io"
	"time"

	"github.com/ksj000625/seance/internal/source"
)

// Report summarizes one Run. It is saved as last_sync.json and read by doctor.
type Report struct {
	Files, Copied, Appended, Generations, Errors int
	Warnings                                     []string
	StartedAt, FinishedAt                        time.Time
}

// ErrLocked means another sync holds backups/.lock.
var ErrLocked = errors.New("another sync is running")

// warnFreeBytes is a variable because Task 3's tests set it: TestRun_FreeSpaceWarning
// raises it, and the other Run tests set it to 0 so the host's free disk can't change results.
//
//lint:ignore U1000 skeleton: used in Task 3
var warnFreeBytes int64 = 10 << 30

//lint:ignore U1000 skeleton: used in Task 3
const warnGenerations = 10

// Run backs up every enumerated source file. A failure on one file is logged and counted, not returned.
func Run(c source.Config, log io.Writer) (Report, error) {
	return Report{}, errors.New("not implemented (Task 3)")
}
