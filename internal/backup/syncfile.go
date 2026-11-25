// Package backup incrementally copies source files byte for byte.
// It keeps no state: the size of a raw backup file is the copy offset.
// It must not import index or parse — backups must keep running when the parser breaks (enforced by arch_test.go).
// No code path overwrites, truncates, or deletes existing backup bytes.
// A source idle for coldAfter when first backed up is stored gzip-compressed as dst.gz (design doc §7).
package backup

import (
	"errors"
	"time"
)

// Action is what SyncFile did to the backup file.
type Action string

// Actions returned by SyncFile.
const (
	None       Action = "none"
	Copy       Action = "copy"
	Compress   Action = "compress"
	Append     Action = "append"
	Generation Action = "generation"
)

// ErrLowDisk means a whole-file write was skipped because it would leave less than minFreeBytes free.
var ErrLowDisk = errors.New("not enough free disk space")

// minFreeBytes is the free-space floor for whole-file writes. A variable because TestMain sets 0
// and TestSyncFile_LowDisk / TestRun_LowDiskSkips raise it.
//
//lint:ignore U1000 skeleton: used in Task 2
var minFreeBytes int64 = 1 << 30

//lint:ignore U1000 skeleton: used in Task 2
const coldAfter = 7 * 24 * time.Hour

//lint:ignore U1000 skeleton: used in Task 2
const edgeSize = 4096

// SyncFile brings dst up to date with src. Rules: design doc §7.
func SyncFile(src, dst string) (Action, error) { return None, errors.New("not implemented (Task 2)") }

//lint:ignore U1000 skeleton: used in Task 2
func prevName(dst string, now time.Time, n int) string { panic("not implemented (Task 2)") }
