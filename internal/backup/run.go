package backup

import (
	"errors"
	"io"
	"time"

	"github.com/ksj000625/seance/internal/source"
)

type Report struct {
	Files, Copied, Appended, Generations, Errors int
	Warnings                                     []string
	StartedAt, FinishedAt                        time.Time
}

var ErrLocked = errors.New("another sync is running")

// Warning thresholds. Variables so tests can lower them.
var (
	//lint:ignore U1000 skeleton: used in Task 3
	warnTotalBytes int64 = 5 << 30
	//lint:ignore U1000 skeleton: used in Task 3
	warnGenerations = 10
)

func Run(c source.Config, log io.Writer) (Report, error) {
	return Report{}, errors.New("not implemented (Task 3)")
}
