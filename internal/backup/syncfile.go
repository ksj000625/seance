// Package backup incrementally copies source files byte for byte.
// It keeps no state: the size of the backup file is the copy offset.
// It must not import index or parse — backups must keep running when the parser breaks (enforced by arch_test.go).
// No code path overwrites, truncates, or deletes existing backup bytes.
package backup

import (
	"errors"
	"time"
)

type Action string

const (
	None       Action = "none"
	Copy       Action = "copy"
	Append     Action = "append"
	Generation Action = "generation"
)

//lint:ignore U1000 skeleton: used in Task 2
const edgeSize = 4096

// SyncFile brings dst up to date with src. Rules: design doc §7.
func SyncFile(src, dst string) (Action, error) { return None, errors.New("not implemented (Task 2)") }

//lint:ignore U1000 skeleton: used in Task 2
func prevName(dst string, now time.Time, n int) string { panic("not implemented (Task 2)") }
