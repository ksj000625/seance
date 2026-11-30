// Package restore builds resume commands and restores deleted sessions.
// Restore only writes to empty slots: it never overwrites an existing file.
package restore

import (
	"strings"

	"github.com/ksj000625/seance/internal/index"
)

// Command returns the argv that resumes s in its source tool.
func Command(s index.SessionRow) []string {
	if s.Harness == "codex" {
		return []string{"codex", "resume", s.NativeID}
	}
	return []string{"claude", "--resume", s.NativeID}
}

// ShellLine returns a copy-pasteable "cd <cwd> && <command>" line, shell-quoted.
func ShellLine(s index.SessionRow) string {
	cmd := strings.Join(Command(s), " ")
	if s.CWD == "" {
		return cmd
	}
	return "cd " + quote(s.CWD) + " && " + cmd
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
