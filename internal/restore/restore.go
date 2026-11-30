package restore

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/ksj000625/seance/internal/index"
	"github.com/ksj000625/seance/internal/source"
)

// codexRestoreSupported is decided by the Task 0 measurement: docs/measurements.md (CODEX_RESTORE = yes)
// shows that copying the rollout file back is enough for `codex resume`; Codex's SQLite is never written.
const codexRestoreSupported = true

// Errors returned by Restore.
var (
	ErrSourcePresent = errors.New("original session file still exists")
	ErrUnsupported   = errors.New("restore not supported for this harness")
)

// Result lists what Restore wrote and skipped.
type Result struct {
	Restored, Skipped []string
	ResumeLine        string
}

// beforeLink is a test hook called right before the temp file is linked into place.
var beforeLink = func(path string) {}

func supported(harness string) bool {
	return harness == "claude" || harness == "codex" && codexRestoreSupported
}

// CanRestore reports whether s is deleted at the source and its harness supports restore.
func CanRestore(s index.SessionRow) bool { return !s.SourcePresent && supported(s.Harness) }

// Restore copies a deleted session back to its original paths, skipping any path that already exists.
func Restore(db *index.DB, c source.Config, key string) (Result, error) {
	var r Result
	s, err := db.Session(key)
	if err != nil {
		return r, err
	}
	if !supported(s.Harness) {
		return r, ErrUnsupported
	}
	files, err := db.Files(key)
	if err != nil {
		return r, err
	}
	var main index.FileRow
	for _, f := range files {
		if f.BackupPath == s.PrimaryBackup {
			main = f
		}
	}
	if main.SourcePath == "" {
		return r, fmt.Errorf("restore %s: primary backup %s not indexed", key, s.PrimaryBackup)
	}
	// Lstat: a symlink, even a dangling one, occupies the slot. The index may be stale, so ask the disk.
	if _, err := os.Lstat(main.SourcePath); err == nil {
		return r, ErrSourcePresent
	} else if !errors.Is(err, fs.ErrNotExist) {
		return r, fmt.Errorf("restore %s: %w", key, err)
	}

	todo := []index.FileRow{main}
	if s.Harness == "claude" {
		kids, err := db.Children(key)
		if err != nil {
			return r, err
		}
		for _, k := range kids {
			kf, err := db.Files(k.Key)
			if err != nil {
				return r, err
			}
			files = append(files, kf...)
		}
		// The walk indexes one current backup per source path, so duplicates are not expected;
		// if one shows up anyway, the first wins and the main file is already taken.
		seen := map[string]bool{main.SourcePath: true}
		for _, f := range files {
			if !seen[f.SourcePath] {
				seen[f.SourcePath] = true
				todo = append(todo, f)
			}
		}
	}

	for _, f := range todo {
		ok, err := restoreFile(filepath.Join(c.DataDir, "backups", filepath.FromSlash(f.BackupPath)), f.SourcePath)
		if ok { // linked, even if the cleanup after it failed
			r.Restored = append(r.Restored, f.SourcePath)
		} else if err == nil {
			r.Skipped = append(r.Skipped, f.SourcePath)
		}
		if err != nil {
			return r, fmt.Errorf("restore %s: %w", f.SourcePath, err)
		}
	}
	r.ResumeLine = ShellLine(s)
	return r, nil
}

// restoreFile links a copy of backup into the empty slot target and reports whether it did.
// It never opens target for writing: the copy goes to a temp file that os.Link puts in place,
// and Link fails with EEXIST if anything took the slot meanwhile.
func restoreFile(backup, target string) (bool, error) {
	if _, err := os.Lstat(target); err == nil {
		return false, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	dir := filepath.Dir(target)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return false, err
	}
	// The name must not end in .jsonl, or a concurrent sync would back it up as a session.
	tmp, err := os.CreateTemp(dir, ".seance-restore-") // mode 0600
	if err != nil {
		return false, err
	}
	defer os.Remove(tmp.Name())
	err = copyBackup(tmp, backup)
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return false, err
	}
	beforeLink(target)
	if err := os.Link(tmp.Name(), target); errors.Is(err, fs.ErrExist) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	if err := os.Remove(tmp.Name()); err != nil {
		return true, err
	}
	return true, syncDir(dir)
}

func copyBackup(w io.Writer, backup string) error {
	rc, err := source.OpenBackup(backup)
	if err != nil {
		return err
	}
	defer rc.Close()
	_, err = io.Copy(w, rc)
	return err
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
