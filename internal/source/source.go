// Package source defines where the backup targets (source tools' session files) live.
// Source files are only ever read.
package source

import (
	"errors"
	"strings"
)

// Harness identifies a source tool whose sessions are backed up.
type Harness string

// Supported harnesses.
const (
	Claude Harness = "claude"
	Codex  Harness = "codex"
)

// File is one source file to back up. Rel is relative to the harness root ("/"-separated).
type File struct {
	Harness Harness
	Rel     string
	Abs     string
}

// Enumerate finds all session files of both harnesses. A missing root yields no files for that harness.
func Enumerate(c Config) ([]File, error) { return nil, errors.New("not implemented (Task 1)") }

// IsBackupArtifact reports whether name is a previous-generation or temp file in the backup folder.
func IsBackupArtifact(name string) bool {
	return strings.Contains(name, ".prev-") || strings.Contains(name, ".tmp-")
}
