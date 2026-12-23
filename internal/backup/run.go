package backup

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/ksj000625/seance/internal/source"
)

// Report summarizes one Run. It is saved as last_sync.json and read by doctor.
// Skipped counts files left for the next run because of ErrLowDisk; they are not Errors.
type Report struct {
	Files, Copied, Compressed, Compacted, Appended, Generations, Skipped, Errors int
	Warnings                                                                     []string
	StartedAt, FinishedAt                                                        time.Time
}

// ErrLocked means another sync holds backups/.lock.
var ErrLocked = errors.New("another sync is running")

// warnFreeBytes is a variable because TestMain sets 0 so the host's free disk can't change
// results, and TestRun_FreeSpaceWarning raises it.
var warnFreeBytes int64 = 10 << 30

const warnGenerations = 10

// Run backs up every enumerated source file. A failure on one file is logged and counted, not returned.
func Run(c source.Config, log io.Writer) (Report, error) {
	r := Report{StartedAt: time.Now(), Warnings: []string{}} // non-nil so last_sync.json holds [] not null
	dir := filepath.Join(c.DataDir, "backups")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return r, fmt.Errorf("create backup dir %s: %w", dir, err)
	}
	lock, err := os.OpenFile(filepath.Join(dir, ".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return r, fmt.Errorf("open lock: %w", err)
	}
	defer lock.Close() // closing releases the flock
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return r, ErrLocked
		}
		return r, fmt.Errorf("lock %s: %w", lock.Name(), err)
	}

	files, err := source.Enumerate(c)
	if err != nil {
		// Enumerate still returned every readable file; each joined error is one path it skipped (#39).
		errs := []error{err}
		if j, ok := err.(interface{ Unwrap() []error }); ok {
			errs = j.Unwrap()
		}
		for _, e := range errs {
			r.Errors++
			fmt.Fprintf(log, "error: %v\n", e)
		}
	}
	r.Files = len(files)
	for _, f := range files {
		act, err := SyncFile(f.Abs, c.BackupPath(f.Harness, f.Rel))
		switch {
		case errors.Is(err, ErrLowDisk):
			r.Skipped++
		case err != nil:
			r.Errors++
			fmt.Fprintf(log, "error: %s: %v\n", f.Abs, err)
		case act == Copy:
			r.Copied++
		case act == Compress:
			r.Compressed++
		case act == Append:
			r.Appended++
		case act == Generation:
			r.Generations++
		}
	}
	compactPass(c, compactNow(), log, &r)
	if r.Skipped > 0 {
		r.Warnings = append(r.Warnings, fmt.Sprintf("skipped %d files: not enough free disk space, will retry next sync", r.Skipped))
	}
	r.Warnings = append(r.Warnings, freeSpaceWarning(c.DataDir, log)...)
	r.Warnings = append(r.Warnings, generationWarnings(c, log)...)
	r.FinishedAt = time.Now()
	return r, nil
}

func freeSpaceWarning(dataDir string, log io.Writer) []string {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dataDir, &st); err != nil {
		fmt.Fprintf(log, "error: statfs %s: %v\n", dataDir, err)
		return nil
	}
	free := st.Bavail * uint64(st.Bsize)
	if free >= uint64(warnFreeBytes) {
		return nil
	}
	return []string{fmt.Sprintf("low free disk space: %d MiB free on the volume holding %s", free>>20, dataDir)}
}

// generationWarnings warns about backup files with more than warnGenerations previous generations.
func generationWarnings(c source.Config, log io.Writer) []string {
	counts := map[string]int{}
	for _, h := range []source.Harness{source.Claude, source.Codex} {
		err := source.WalkBackups(c, h, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				// One unreadable directory must not hide warnings for the rest.
				fmt.Fprintf(log, "error: scan generations at %s: %v\n", path, err)
				if d != nil && d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			name := d.Name()
			if d.IsDir() || name == ".lock" || strings.Contains(name, ".tmp-") {
				return nil
			}
			if i := strings.Index(name, ".prev-"); i >= 0 {
				counts[filepath.Join(filepath.Dir(path), strings.TrimSuffix(name[:i], ".gz"))]++
			}
			return nil
		})
		// The callback never fails, so err can only come from resolving backups/<h>.
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			fmt.Fprintf(log, "error: scan generations in %s: %v\n", c.BackupPath(h, ""), err)
		}
	}
	var out []string
	for p, n := range counts {
		if n > warnGenerations {
			out = append(out, fmt.Sprintf("%s has %d previous generations", p, n))
		}
	}
	sort.Strings(out)
	return out
}
