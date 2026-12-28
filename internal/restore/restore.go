package restore

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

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
	ErrNoParent      = errors.New("subagent session whose parent session is not indexed")
)

// Result lists what Restore wrote and skipped.
type Result struct {
	Restored, Skipped []string
	Failed            []string // paths that could not be restored; Restore also returns an error
	ResumeLine        string
}

// beforeLink is a test hook called right before the temp file is linked into place.
var beforeLink = func(path string) {}

func supported(harness string) bool {
	return harness == "claude" || harness == "codex" && codexRestoreSupported
}

// mainFile returns the files row of s's primary backup.
func mainFile(db *index.DB, s index.SessionRow) (index.FileRow, error) {
	files, err := db.Files(s.Key)
	if err != nil {
		return index.FileRow{}, err
	}
	for _, f := range files {
		if f.BackupPath == s.PrimaryBackup {
			return f, nil
		}
	}
	return index.FileRow{}, fmt.Errorf("session %s: primary backup %s not indexed", s.Key, s.PrimaryBackup)
}

// present asks the disk, not the possibly stale index. Lstat: a symlink, even a dangling one, counts.
// Codex candidates include the archived and compressed forms of the same rollout.
func present(c source.Config, harness, path string) (bool, error) {
	for _, p := range index.SourceCandidates(c, source.Harness(harness), path) {
		if _, err := os.Lstat(p); err == nil {
			return true, nil
		} else if !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
	}
	return false, nil
}

// Present reports whether s's main session file exists on disk, the same check Restore uses.
func Present(db *index.DB, c source.Config, s index.SessionRow) (bool, error) {
	main, err := mainFile(db, s)
	if err != nil {
		return false, err
	}
	return present(c, s.Harness, main.SourcePath)
}

// CanRestore reports whether s is deleted at the source and its harness supports restore.
func CanRestore(s index.SessionRow) bool { return !s.SourcePresent && supported(s.Harness) }

// Restore copies a deleted session back to its original paths, skipping any path that already exists.
// Subagent files go first and a failed one does not stop the rest; the main file goes last.
// If the main file is already there (a rerun after a failed subagent file, #42), Restore fills only the
// missing subagent files, and returns ErrSourcePresent when there is nothing to fill.
// A Claude subagent key restores its parent session instead.
func Restore(db *index.DB, c source.Config, key string) (Result, error) {
	var r Result
	s, err := db.Session(key)
	if err != nil {
		return r, err
	}
	if !supported(s.Harness) {
		return r, ErrUnsupported
	}
	if s.Harness == "claude" && s.ParentKey != "" {
		// A subagent cannot be resumed on its own: restore its parent session, which brings it back too (#53).
		p, err := db.Session(s.ParentKey)
		if errors.Is(err, index.ErrNotFound) {
			return r, fmt.Errorf("restore %s: %w (%s)", key, ErrNoParent, s.ParentKey)
		} else if err != nil {
			return r, err
		}
		s, key = p, p.Key
	}
	main, err := mainFile(db, s)
	if err != nil {
		return r, err
	}
	mainPresent, err := present(c, s.Harness, main.SourcePath)
	if err != nil {
		return r, fmt.Errorf("restore %s: %w", key, err)
	}
	if mainPresent && s.Harness != "claude" {
		return r, ErrSourcePresent
	}

	type slot struct {
		f       index.FileRow
		key     string // the session this file belongs to
		primary bool   // the session's primary backup: filling it marks the session present
	}
	var todo []slot
	if s.Harness == "claude" {
		kids, err := db.Children(key)
		if err != nil {
			return r, err
		}
		// The walk indexes one current backup per source path, so duplicates are not expected;
		// if one shows up anyway, the first wins and the main file is already taken.
		seen := map[string]bool{main.SourcePath: true}
		add := func(k index.SessionRow) error {
			files, err := db.Files(k.Key)
			for _, f := range files {
				if !seen[f.SourcePath] {
					seen[f.SourcePath] = true
					todo = append(todo, slot{f, k.Key, f.BackupPath == k.PrimaryBackup})
				}
			}
			return err
		}
		if err := add(s); err != nil {
			return r, err
		}
		for _, k := range kids {
			if err := add(k); err != nil {
				return r, err
			}
		}
	}
	if mainPresent {
		r.Skipped = append(r.Skipped, main.SourcePath)
	} else {
		todo = append(todo, slot{main, key, true})
	}

	root := c.Root(source.Harness(s.Harness))
	var errs []error
	for _, t := range todo {
		ok, err := restoreFile(filepath.Join(c.DataDir, "backups", filepath.FromSlash(t.f.BackupPath)), t.f.SourcePath, root)
		switch {
		case ok: // linked; err, if any, is from the cleanup after it, and the file is in place
			r.Restored = append(r.Restored, t.f.SourcePath)
		case err == nil:
			r.Skipped = append(r.Skipped, t.f.SourcePath)
		default:
			r.Failed = append(r.Failed, t.f.SourcePath)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("restore %s: %w", t.f.SourcePath, err))
		}
		if (ok || err == nil) && t.primary && t.key != key {
			errs = append(errs, db.MarkPresent(t.key)) // a restored subagent session is back too
		}
	}
	if mainPresent && len(r.Restored) == 0 && len(r.Failed) == 0 {
		return Result{}, ErrSourcePresent // nothing was missing
	}
	if mainPresent || !slices.Contains(r.Failed, main.SourcePath) {
		errs = append(errs, db.MarkPresent(key)) // the main slot is filled
	}
	r.ResumeLine = ShellLine(s)
	return r, errors.Join(errs...)
}

// insideRoot checks that target, after resolving symlinks in its existing ancestors, lies below root.
// A root that is itself a symlink is fine: both sides are resolved.
func insideRoot(target, root string) error {
	root, target = filepath.Clean(root), filepath.Clean(target)
	if rel, err := filepath.Rel(root, target); err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
		return fmt.Errorf("%s is outside %s", target, root)
	}
	realRoot, err := realPath(root)
	if err != nil {
		return err
	}
	realDir, err := realPath(filepath.Dir(target))
	if err != nil {
		return err
	}
	if rel, err := filepath.Rel(realRoot, realDir); err != nil || rel == ".." || strings.HasPrefix(rel, "../") {
		return fmt.Errorf("%s resolves outside %s", target, root)
	}
	return nil
}

// realPath resolves symlinks in the longest existing prefix of p and appends the rest unchanged.
// A dangling symlink on the way is an error, not a missing directory.
func realPath(p string) (string, error) {
	rest := ""
	for {
		r, err := filepath.EvalSymlinks(p)
		if err == nil {
			return filepath.Join(r, rest), nil
		}
		if !errors.Is(err, fs.ErrNotExist) || filepath.Dir(p) == p {
			return "", err
		}
		// p exists but does not resolve: a dangling symlink, whose target could be anywhere.
		if _, lerr := os.Lstat(p); lerr == nil {
			return "", fmt.Errorf("%s is a dangling symlink", p)
		}
		rest = filepath.Join(filepath.Base(p), rest)
		p = filepath.Dir(p)
	}
}

// restoreFile links a copy of backup into the empty slot target and reports whether it did.
// It never opens target for writing: the copy goes to a temp file that os.Link puts in place,
// and Link fails with EEXIST if anything took the slot meanwhile.
func restoreFile(backup, target, root string) (bool, error) {
	if err := insideRoot(target, root); err != nil {
		return false, err
	}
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
