// Package source defines where the backup targets (source tools' session files) live.
// Source files are only ever read.
package source

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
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
func Enumerate(c Config) ([]File, error) {
	var out []File
	claude := func(rel string) bool { return strings.HasSuffix(rel, ".jsonl") }
	// Codex: sessions/ recursive, archived_sessions/ direct children only.
	codex := func(rel string) bool {
		name := filepath.Base(rel)
		if !strings.HasPrefix(name, "rollout-") || !(strings.HasSuffix(name, ".jsonl") || strings.HasSuffix(name, ".jsonl.zst")) {
			return false
		}
		return strings.HasPrefix(rel, "sessions/") || filepath.Dir(rel) == "archived_sessions"
	}
	for _, w := range []struct {
		h     Harness
		match func(rel string) bool
	}{{Claude, claude}, {Codex, codex}} {
		// WalkDir Lstats the root, so a symlinked root would silently yield nothing: resolve it first.
		root, err := filepath.EvalSymlinks(c.Root(w.h))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("resolve %s root: %w", w.h, err)
		}
		err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				// A path vanishing mid-walk (session deleted during sync) must not fail the whole harness.
				if errors.Is(err, fs.ErrNotExist) && path != root {
					if d != nil && d.IsDir() {
						return fs.SkipDir
					}
					return nil
				}
				return err
			}
			if d.Type()&fs.ModeSymlink != 0 || d.IsDir() || IsBackupArtifact(d.Name()) {
				return nil
			}
			r, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			rel := filepath.ToSlash(r)
			if w.match(rel) {
				out = append(out, File{Harness: w.h, Rel: rel, Abs: path})
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("enumerate %s: %w", w.h, err)
		}
	}
	return out, nil
}

// IsBackupArtifact reports whether name is a previous-generation or temp file in the backup folder.
func IsBackupArtifact(name string) bool {
	return strings.Contains(name, ".prev-") || strings.Contains(name, ".tmp-")
}
