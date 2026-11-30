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
	argv := Command(s)
	argv[len(argv)-1] = word(argv[len(argv)-1])
	cmd := strings.Join(argv, " ")
	if s.CWD == "" {
		return cmd
	}
	return "cd " + quote(s.CWD) + " && " + cmd
}

// word quotes s unless it is non-empty and made only of [A-Za-z0-9._-].
func word(s string) string {
	safe := s != ""
	for _, r := range s {
		safe = safe && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._-", r))
	}
	if safe {
		return s
	}
	return quote(s)
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
