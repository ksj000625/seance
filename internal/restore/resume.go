// Package restore builds resume commands and restores deleted sessions.
// Restore only writes to empty slots: it never overwrites an existing file.
package restore

import "github.com/ksj000625/seance/internal/index"

// Command returns the argv that resumes s in its source tool.
func Command(s index.SessionRow) []string { panic("not implemented (Task 9)") }

// ShellLine returns a copy-pasteable "cd <cwd> && <command>" line, shell-quoted.
func ShellLine(s index.SessionRow) string { panic("not implemented (Task 9)") }
