// Package backup incrementally copies source files byte for byte.
// It keeps no state: the size of a raw backup file is the copy offset.
// It must not import index or parse — backups must keep running when the parser breaks (enforced by arch_test.go).
// No code path overwrites or truncates backup bytes. Only two names are removed: a dst.gz already linked
// under .gz.prev-* once its raw replacement is in place, and a raw dst once dst.gz is proven identical to it (compaction).
// A source idle for coldAfter when first backed up is stored gzip-compressed as dst.gz (design doc §7).
package backup

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Action is what SyncFile did to the backup file.
type Action string

// Actions returned by SyncFile.
const (
	None       Action = "none"
	Copy       Action = "copy"
	Compress   Action = "compress"
	Append     Action = "append"
	Generation Action = "generation"
)

// ErrLowDisk means a whole-file write was skipped because it would leave less than minFreeBytes free.
var ErrLowDisk = errors.New("not enough free disk space")

// minFreeBytes is the free-space floor for whole-file writes. A variable because TestMain sets 0
// and TestSyncFile_LowDisk / TestRun_LowDiskSkips raise it.
var minFreeBytes int64 = 1 << 30

const coldAfter = 7 * 24 * time.Hour

const edgeSize = 4096

// afterRename runs after the raw copy replacing a dst.gz is renamed into place and before the
// dst.gz name is removed. TestSyncFile_ColdResumedInterrupted makes it fail.
var afterRename = func() error { return nil }

// afterSrcStat runs once the source size for a write is measured. TestSyncFile_AppendDuringCompressDetected
// appends to the source there; TestSyncFile_BackupMtimeIsObservationTime records the time there.
var afterSrcStat = func() {}

// SyncFile brings dst up to date with src. Rules: design doc §7.
//
// Every write stamps the backup's atime and mtime with t0, taken before the source is stat-ed,
// so a source ctime before the backup's mtime means the source is unchanged since that write.
// ctime, not mtime: it can't be set back, so a rewrite with a restored mtime is still caught.
// A metadata-only change (chmod, xattr) also moves ctime and costs one full check.
func SyncFile(src, dst string) (Action, error) {
	t0 := time.Now()
	fi, err := os.Stat(src)
	if err != nil {
		return None, err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return None, err
	}
	gz := dst + ".gz"
	gzFi, gzErr := os.Stat(gz)
	if gzErr != nil && !errors.Is(gzErr, os.ErrNotExist) {
		return None, gzErr
	}
	dstFi, err := os.Stat(dst)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return None, err
	}
	// Unchanged since the write that stamped the backup: neither file is opened. When both dst and
	// dst.gz exist, the cleanup below runs first.
	if dstFi == nil && gzFi != nil && upToDate(fi, gzFi, t0) ||
		dstFi != nil && gzFi == nil && fi.Size() == dstFi.Size() && upToDate(fi, dstFi, t0) {
		return None, nil
	}

	sf, err := os.Open(src)
	if err != nil {
		return None, err
	}
	defer sf.Close()
	// Re-stat the open file: if src was replaced after os.Stat, size and data must come from the same file.
	if fi, err = sf.Stat(); err != nil {
		return None, err
	}
	srcSize := fi.Size() // measured once: bytes appended after this wait for the next run
	afterSrcStat()
	if dstFi == nil {
		if gzErr == nil {
			return syncGz(sf, srcSize, dst, t0)
		}
		if err := checkSpace(dst, srcSize); err != nil {
			return None, err
		}
		if !strings.HasSuffix(dst, ".zst") && time.Since(fi.ModTime()) > coldAfter {
			return result(Compress, compressCopy(sf, srcSize, gz, t0, nil))
		}
		return result(Copy, fullCopy(sf, srcSize, dst, t0))
	}
	if gzErr == nil {
		df, err := os.Open(dst)
		if err != nil {
			return None, err
		}
		want, err := gzComment(df, dstFi.Size())
		df.Close() // read-only: a close error loses nothing
		if err != nil {
			return None, err
		}
		if gzHeaderComment(gz) == want {
			same, err := gzEqual(gz, dst)
			if err != nil {
				return None, err
			}
			if same {
				// A compaction stopped before removing dst. Allowed removal: dst's bytes are proven to be in dst.gz.
				if err := os.Remove(dst); err != nil {
					return None, err
				}
				if err := syncDir(filepath.Dir(dst)); err != nil {
					return None, err
				}
				return syncGz(sf, srcSize, dst, t0)
			}
		}
		// A run stopped between renaming dst into place and removing dst.gz: dst is current.
		// No free-space check: linking and removing a name writes no file, and the bytes stay under .gz.prev.
		if err := linkPrev(gz); err != nil {
			return None, err
		}
		// Allowed removal: the bytes live on under the .gz.prev link and dst is current.
		if err := os.Remove(gz); err != nil {
			return None, err
		}
	}

	dstSize := dstFi.Size()
	same := false
	if strings.HasSuffix(dst, ".zst") {
		if srcSize == dstSize {
			if same, err = edgesEqual(sf, dst, dstSize); err != nil {
				return None, err
			}
		}
		if same {
			return None, nil
		}
		return result(Generation, generation(sf, srcSize, dst, t0))
	}
	if srcSize >= dstSize {
		if same, err = edgesEqual(sf, dst, dstSize); err != nil {
			return None, err
		}
	}
	switch {
	case !same:
		return result(Generation, generation(sf, srcSize, dst, t0))
	case srcSize > dstSize:
		return result(Append, appendTail(sf, dstSize, srcSize, dst, t0))
	}
	return None, nil
}

// upToDate reports whether src's ctime is before the backup's mtime (its t0 stamp). A stamp after
// this run's t0 is not trusted: the wall clock was set back since, and later source writes could
// look older than it. Without a syscall.Stat_t it reports false. Either false means a full check.
func upToDate(src, backup os.FileInfo, t0 time.Time) bool {
	st, ok := src.Sys().(*syscall.Stat_t)
	stamp := backup.ModTime()
	return ok && !stamp.After(t0) && time.Unix(st.Ctimespec.Unix()).Before(stamp)
}

// result reports None for a failed action.
func result(a Action, err error) (Action, error) {
	if err != nil {
		return None, err
	}
	return a, nil
}

// syncGz handles the case where only dst.gz exists.
func syncGz(sf *os.File, srcSize int64, dst string, t0 time.Time) (Action, error) {
	gz := dst + ".gz"
	want, err := gzComment(sf, srcSize)
	if err != nil {
		return None, err
	}
	if gzHeaderComment(gz) == want {
		return None, nil
	}
	if err := checkSpace(dst, srcSize); err != nil {
		return None, err
	}
	if err := linkPrev(gz); err != nil {
		return None, err
	}
	if err := fullCopy(sf, srcSize, dst, t0); err != nil {
		return None, err
	}
	if err := afterRename(); err != nil {
		return None, fmt.Errorf("after rename %s: %w", dst, err)
	}
	// Allowed removal: the bytes live on under the .gz.prev link and dst is current.
	if err := os.Remove(gz); err != nil {
		return None, err
	}
	return Generation, nil
}

// gzHeaderComment returns the gzip header comment of path, or "" if it can't be read
// (a read error counts as a mismatch).
func gzHeaderComment(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return ""
	}
	return zr.Header.Comment
}

// gzComment is the header record for the first size bytes of src.
func gzComment(src *os.File, size int64) (string, error) {
	head, tail, err := edges(src, size)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("seance1 size=%d head=%x tail=%x", size, sha256.Sum256(head), sha256.Sum256(tail)), nil
}

// edges returns f's [0, min(edgeSize,size)) and [max(0,size-edgeSize), size).
func edges(f *os.File, size int64) (head, tail []byte, err error) {
	head = make([]byte, min(edgeSize, size))
	if _, err = f.ReadAt(head, 0); err != nil {
		return nil, nil, fmt.Errorf("read %s: %w", f.Name(), err)
	}
	tail = make([]byte, min(edgeSize, size))
	if _, err = f.ReadAt(tail, size-int64(len(tail))); err != nil {
		return nil, nil, fmt.Errorf("read %s: %w", f.Name(), err)
	}
	return head, tail, nil
}

// edgesEqual compares dst's head and tail windows with the same offsets in src.
func edgesEqual(src *os.File, dst string, dstSize int64) (bool, error) {
	df, err := os.Open(dst)
	if err != nil {
		return false, err
	}
	defer df.Close()
	dh, dt, err := edges(df, dstSize)
	if err != nil {
		return false, err
	}
	sh, st, err := edges(src, dstSize)
	if err != nil {
		return false, err
	}
	return bytes.Equal(dh, sh) && bytes.Equal(dt, st), nil
}

// checkSpace returns ErrLowDisk if writing size bytes next to dst would leave less than minFreeBytes.
func checkSpace(dst string, size int64) error {
	var st syscall.Statfs_t
	if err := syscall.Statfs(filepath.Dir(dst), &st); err != nil {
		return fmt.Errorf("statfs %s: %w", filepath.Dir(dst), err)
	}
	if st.Bavail*uint64(st.Bsize) < uint64(size)+uint64(minFreeBytes) {
		return ErrLowDisk
	}
	return nil
}

// generation keeps dst under a .prev name, then replaces it with a full copy.
func generation(sf *os.File, srcSize int64, dst string, t0 time.Time) error {
	if err := checkSpace(dst, srcSize); err != nil {
		return err
	}
	if err := linkPrev(dst); err != nil {
		return err
	}
	return fullCopy(sf, srcSize, dst, t0)
}

// linkPrev keeps path's current file under a .prev name. If an earlier run linked the same
// file and then failed, that link is reused so a retry doesn't count as another generation.
func linkPrev(path string) error {
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	ents, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	prefix := filepath.Base(path) + ".prev-"
	for _, e := range ents {
		if !strings.HasPrefix(e.Name(), prefix) {
			continue
		}
		if pfi, err := os.Stat(filepath.Join(dir, e.Name())); err == nil && os.SameFile(pfi, fi) {
			return nil
		}
	}
	now := time.Now()
	for n := 1; ; n++ {
		err := os.Link(path, prevName(path, now, n))
		if !os.IsExist(err) {
			return err
		}
	}
}

func appendTail(sf *os.File, dstSize, srcSize int64, dst string, t0 time.Time) error {
	f, err := os.OpenFile(dst, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	if _, err := io.CopyN(f, io.NewSectionReader(sf, dstSize, srcSize-dstSize), srcSize-dstSize); err != nil {
		return fmt.Errorf("append %s to %s: %w", sf.Name(), dst, err)
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	// If this fails, dst keeps the append's mtime; a source write during the append could then be skipped.
	return os.Chtimes(dst, t0, t0)
}

func fullCopy(sf *os.File, srcSize int64, dst string, t0 time.Time) error {
	return writeTmp(dst, t0, func(w io.Writer) error {
		if _, err := io.CopyN(w, io.NewSectionReader(sf, 0, srcSize), srcSize); err != nil {
			return fmt.Errorf("copy %s: %w", sf.Name(), err)
		}
		return nil
	})
}

func compressCopy(sf *os.File, srcSize int64, gz string, t0 time.Time, check func(tmp string) error) error {
	comment, err := gzComment(sf, srcSize)
	if err != nil {
		return err
	}
	return writeTmpChecked(gz, t0, func(w io.Writer) error {
		zw := gzip.NewWriter(w)
		zw.Comment = comment
		if _, err := io.CopyN(zw, io.NewSectionReader(sf, 0, srcSize), srcSize); err != nil {
			return fmt.Errorf("copy %s: %w", sf.Name(), err)
		}
		return zw.Close()
	}, check)
}

// writeTmp is writeTmpChecked without a check.
func writeTmp(target string, t0 time.Time, fill func(io.Writer) error) error {
	return writeTmpChecked(target, t0, fill, nil)
}

// writeTmpChecked writes target.tmp-<pid>, fsyncs it, runs check on it if non-nil, stamps it with t0,
// and renames it to target. Stamping before the rename means target never carries a write-time mtime newer than t0.
func writeTmpChecked(target string, t0 time.Time, fill func(io.Writer) error, check func(tmp string) error) error {
	tmp := target + ".tmp-" + strconv.Itoa(os.Getpid())
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	err = fill(f)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && check != nil {
		err = check(tmp)
	}
	if err == nil {
		err = os.Chtimes(tmp, t0, t0)
	}
	if err == nil {
		err = os.Rename(tmp, target)
	}
	if err != nil {
		_ = os.Remove(tmp) // best effort: tmp is never a backup
		return fmt.Errorf("write %s: %w", target, err)
	}
	return nil
}

func prevName(dst string, now time.Time, n int) string {
	return dst + ".prev-" + now.Format("20060102T150405") + "-" + strconv.Itoa(n)
}
