package backup

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ksj000625/seance/internal/source"
)

// compactBudget caps the raw bytes one compaction pass reads, so a large backlog spreads over many runs.
// A variable so TestRun_CompactBudget can lower it.
var compactBudget int64 = 256 << 20

// compactNow is the compaction pass's t0. Tests move it forward to make backups idle.
var compactNow = time.Now

// beforeRawRemove runs after dst.gz is renamed into place and its directory fsynced, before the raw
// dst name is removed. TestCompactFile_InterruptedBeforeRemove makes it fail.
var beforeRawRemove = func() error { return nil }

// afterGzFill runs on the fsynced temp .gz before it is checked. TestCompactFile_CheckFailsKeepsRaw corrupts it.
var afterGzFill = func(tmp string) {}

// compactPass replaces idle raw backups with .gz copies until compactBudget is used (design doc for #20).
// Every attempt counts toward the budget, failed or not, since each one may read the whole file (#43);
// a permission error, which fails before reading, does not.
// Per-file and walk failures are logged and counted in r; they never stop the pass.
func compactPass(c source.Config, t0 time.Time, log io.Writer, r *Report) {
	var used int64
	for _, h := range []source.Harness{source.Claude, source.Codex} {
		top := c.BackupPath(h, "")
		root := c.Root(h)
		stop := false
		err := source.WalkBackups(c, h, func(dst string, d fs.DirEntry, err error) error {
			if err != nil {
				r.Errors++
				fmt.Fprintf(log, "error: compact scan %s: %v\n", dst, err)
				if d != nil && d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				return nil
			}
			rel, err := filepath.Rel(top, dst)
			if err != nil {
				return err
			}
			ok, err := compactable(dst, filepath.Join(root, rel), t0)
			if err != nil {
				r.Errors++
				fmt.Fprintf(log, "error: compact %s: %v\n", dst, err)
				return nil
			}
			if !ok {
				return nil
			}
			fi, err := d.Info()
			if err != nil {
				r.Errors++
				fmt.Fprintf(log, "error: compact %s: %v\n", dst, err)
				return nil
			}
			if used > 0 && used+fi.Size() > compactBudget {
				stop = true
				return fs.SkipAll
			}
			done := true
			if _, err = os.Lstat(dst + ".gz"); err == nil {
				if done, err = finishCompaction(dst); err != nil {
					err = fmt.Errorf("compact %s: %w", dst, err)
				}
			} else {
				err = compactFile(dst, t0) // its own dst.gz check reports any other Lstat error
			}
			// Any attempt may have read the whole file, so it uses the budget (#43), except a permission
			// error: it fails before reading, and charging it every run would starve the files after it.
			if !errors.Is(err, fs.ErrPermission) {
				used += fi.Size()
			}
			switch {
			case errors.Is(err, ErrLowDisk):
				// Free space won't come back within this run: one skip, not the whole backlog every run.
				r.Skipped++
				stop = true
				return fs.SkipAll
			case err != nil:
				r.Errors++
				fmt.Fprintf(log, "error: %v\n", err) // err already reads "compact <path>: ..."
			case done:
				r.Compacted++
			}
			return nil
		})
		if errors.Is(err, fs.ErrNotExist) {
			if _, lerr := os.Lstat(top); lerr == nil {
				err = fmt.Errorf("%s is a dangling symlink: %w", top, err) // unmounted volume, say
			} else {
				err = nil // no backups for this harness yet
			}
		}
		if err != nil {
			r.Errors++
			fmt.Fprintf(log, "error: compact scan %s: %v\n", top, err)
		}
		if stop {
			return
		}
	}
}

// compactable reports whether the pass should act on the raw backup dst (design doc for #20, "Candidate"):
// it is idle and has no dst.gz, or a compaction of it stopped before removing dst and src is gone.
// A missing src counts as idle. With a live src, a stopped compaction is SyncFile's to finish.
func compactable(dst, src string, t0 time.Time) (bool, error) {
	// Only raw session backups: both harnesses back up *.jsonl, so this also skips .gz, .zst,
	// .prev-*, .tmp-*, .lock, and files the backup engine never wrote (such as .DS_Store).
	if !strings.HasSuffix(filepath.Base(dst), ".jsonl") {
		return false, nil
	}
	dfi, err := os.Lstat(dst) // Lstat: a symlink is not a backup we wrote
	if err != nil {
		return false, err
	}
	if !dfi.Mode().IsRegular() {
		return false, nil
	}
	if m := dfi.ModTime(); m.After(t0) || t0.Sub(m) <= coldAfter {
		return false, nil
	}
	_, gzErr := os.Lstat(dst + ".gz")
	if gzErr != nil && !errors.Is(gzErr, os.ErrNotExist) {
		return false, gzErr
	}
	sfi, err := os.Stat(src)
	if errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		// A source that cannot be stat'ed is unknown, so not idle, as the index treats it. Not counted
		// as an error: an unreadable directory would add one per backup on every run (#39).
		return false, nil
	}
	if gzErr == nil {
		return false, nil // source present: SyncFile finishes a raw + .gz pair
	}
	return sfi.Size() == dfi.Size() && upToDate(sfi, dfi, t0), nil
}

// compactFile replaces the raw backup dst with dst.gz. The dst name is removed only after the temp
// .gz decompresses to exactly dst, is renamed into place, and the directory is fsynced.
func compactFile(dst string, t0 time.Time) error {
	if err := compact(dst, t0); err != nil {
		return fmt.Errorf("compact %s: %w", dst, err)
	}
	return nil
}

func compact(dst string, t0 time.Time) error {
	gz := dst + ".gz"
	// writeTmpChecked's rename would replace an existing dst.gz; never rely on the caller to check.
	if _, err := os.Lstat(gz); err == nil {
		return fmt.Errorf("%s already exists", gz)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	f, err := os.Open(dst)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if err := checkSpace(gz, fi.Size()); err != nil {
		return err
	}
	err = compressCopy(f, fi.Size(), gz, t0, func(tmp string) error {
		afterGzFill(tmp)
		same, err := gzEqual(tmp, dst)
		if err == nil && !same {
			err = errors.New("compressed copy differs from the raw backup")
		}
		return err
	})
	if err != nil {
		return err
	}
	dir := filepath.Dir(dst)
	if err := syncDir(dir); err != nil {
		return err
	}
	if err := beforeRawRemove(); err != nil {
		return err
	}
	// Allowed removal: dst's bytes are proven to be in the fsynced, renamed dst.gz.
	if err := os.Remove(dst); err != nil {
		return err
	}
	return syncDir(dir)
}

// finishCompaction removes the raw dst when dst.gz's header record and full decompression both match it:
// a compaction stopped before removing dst. Otherwise it reports false and leaves both files.
func finishCompaction(dst string) (bool, error) {
	df, err := os.Open(dst)
	if err != nil {
		return false, err
	}
	fi, err := df.Stat()
	if err != nil {
		df.Close()
		return false, err
	}
	want, err := gzComment(df, fi.Size())
	df.Close() // read-only: a close error loses nothing
	if err != nil {
		return false, err
	}
	gz := dst + ".gz"
	if gzHeaderComment(gz) != want {
		return false, nil
	}
	if same, err := gzEqual(gz, dst); err != nil || !same {
		return false, err
	}
	// Allowed removal: dst's bytes are proven to be in dst.gz.
	if err := os.Remove(dst); err != nil {
		return false, err
	}
	return true, syncDir(filepath.Dir(dst))
}

// gzEqual reports whether a full decompression of gz equals raw byte for byte. A corrupt or
// truncated gzip stream reports false.
func gzEqual(gz, raw string) (bool, error) {
	gf, err := os.Open(gz)
	if err != nil {
		return false, err
	}
	defer gf.Close()
	rf, err := os.Open(raw)
	if err != nil {
		return false, err
	}
	defer rf.Close()
	zr, err := gzip.NewReader(gf)
	if err != nil {
		return false, nil
	}
	got := make([]byte, 64<<10)
	want := make([]byte, len(got))
	for {
		// Read, not io.ReadFull: ReadFull would turn a truncated stream's ErrUnexpectedEOF into a clean end.
		n, zerr := zr.Read(got)
		if n > 0 {
			if _, err := io.ReadFull(rf, want[:n]); errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return false, nil
			} else if err != nil {
				return false, err
			}
			if !bytes.Equal(got[:n], want[:n]) {
				return false, nil
			}
		}
		if zerr == io.EOF {
			break
		}
		if zerr != nil {
			return false, nil
		}
	}
	n, err := rf.Read(want[:1])
	if n > 0 {
		return false, nil
	}
	if err == io.EOF {
		return true, nil
	}
	return false, err
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
