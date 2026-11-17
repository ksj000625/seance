// Package restore builds resume commands and restores deleted sessions.
// Restore only writes to empty slots: it never overwrites an existing file.
package restore

import "github.com/ksj000625/seance/internal/index"

func Command(s index.SessionRow) []string { panic("not implemented (Task 9)") }
func ShellLine(s index.SessionRow) string { panic("not implemented (Task 9)") }
