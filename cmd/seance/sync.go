package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/ksj000625/seance/internal/backup"
	"github.com/ksj000625/seance/internal/index"
	"github.com/ksj000625/seance/internal/source"
)

const maxLogBytes = 10 << 20

// syncReport is last_sync.json: the backup report plus the outcome of the index step that follows,
// so doctor can show an index that keeps failing (restore, show, and the web UI depend on it).
type syncReport struct {
	backup.Report
	IndexError      string `json:",omitempty"` // Open or Update failed; state.db may be stale
	IndexUnreadable int    `json:",omitempty"` // backups the index could not open or read
}

// loadConfig reads config.json, falling back to the current environment before `seance install`.
func loadConfig() (source.Config, error) {
	def, err := source.DefaultConfig()
	if err != nil {
		return source.Config{}, err
	}
	c, err := source.LoadConfig(def.DataDir)
	if errors.Is(err, os.ErrNotExist) {
		return def, nil
	}
	return c, err
}

func runSync(args []string) int {
	c, err := loadConfig()
	if err != nil {
		fmt.Fprintln(os.Stderr, "sync:", err)
		return 1
	}
	rotateLog(filepath.Join(c.DataDir, "logs", "sync.log"))

	r, err := backup.Run(c, os.Stderr)
	if errors.Is(err, backup.ErrLocked) {
		fmt.Println("sync: another sync is running, skipping")
		return 0
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "sync:", err)
		return 1
	}
	// Until the index step overwrites it, the report says the index has not finished, so a sync that
	// dies while indexing does not leave doctor showing "ok".
	rep := syncReport{Report: r, IndexError: "index has not finished (running now, or the last sync stopped while indexing)"}
	if err := saveReport(c.DataDir, rep); err != nil {
		fmt.Fprintln(os.Stderr, "sync:", err)
		return 1
	}
	for _, w := range r.Warnings {
		fmt.Println("warning:", w)
	}
	fmt.Printf("sync: files=%d copied=%d compressed=%d compacted=%d appended=%d generations=%d skipped=%d errors=%d in %s\n",
		r.Files, r.Copied, r.Compressed, r.Compacted, r.Appended, r.Generations, r.Skipped, r.Errors,
		r.FinishedAt.Sub(r.StartedAt).Round(time.Millisecond))
	// The backup succeeded; a broken index must not turn that into a failed sync, only into a
	// report doctor shows.
	ur, err := indexBackups(c, false, os.Stdout, os.Stderr)
	rep.IndexError = ""
	if err != nil {
		fmt.Fprintln(os.Stderr, "index:", err)
		rep.IndexError = err.Error()
	}
	rep.IndexUnreadable = ur.Unreadable
	if err := saveReport(c.DataDir, rep); err != nil {
		fmt.Fprintln(os.Stderr, "sync:", err)
	}
	return 0
}

// indexBackups updates state.db from the backups, emptying it first when reset is set.
// Per-file failures go to log; the summary and warnings go to out.
func indexBackups(c source.Config, reset bool, out, log io.Writer) (index.UpdateReport, error) {
	start := time.Now()
	db, err := index.Open(filepath.Join(c.DataDir, "state.db"))
	if err != nil {
		return index.UpdateReport{}, err
	}
	defer db.Close()
	if reset {
		if err := db.Reset(); err != nil {
			return index.UpdateReport{}, err
		}
	}
	r, err := db.Update(c, log)
	if err != nil {
		return r, err
	}
	for _, w := range r.Warnings {
		fmt.Fprintln(out, "warning:", w)
	}
	fmt.Fprintf(out, "index: parsed=%d failed=%d in %s\n", r.Parsed, r.Failed, time.Since(start).Round(time.Millisecond))
	return r, nil
}

// rotateLog renames path to path+".1" when it exceeds maxLogBytes, replacing an old ".1".
// Logs are not backup data. Failures are ignored: a log that cannot rotate must not stop a sync.
func rotateLog(path string) {
	if fi, err := os.Stat(path); err == nil && fi.Size() > maxLogBytes {
		os.Rename(path, path+".1")
	}
}

// saveReport writes last_sync.json through a temp file in the same directory, so readers never see a partial file.
func saveReport(dataDir string, r syncReport) error {
	b, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return fmt.Errorf("encode report: %w", err)
	}
	tmp, err := os.CreateTemp(dataDir, "last_sync.json.tmp-")
	if err != nil {
		return fmt.Errorf("create temp report: %w", err)
	}
	defer os.Remove(tmp.Name()) // no-op after a successful rename
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		return fmt.Errorf("write temp report: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return fmt.Errorf("sync temp report: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp report: %w", err)
	}
	dst := filepath.Join(dataDir, "last_sync.json")
	if err := os.Rename(tmp.Name(), dst); err != nil {
		return fmt.Errorf("rename report to %s: %w", dst, err)
	}
	return nil
}

func runReindex(args []string) int {
	c, err := loadConfig()
	if err != nil {
		fmt.Fprintln(os.Stderr, "reindex:", err)
		return 1
	}
	if _, err := indexBackups(c, true, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "reindex:", err)
		return 1
	}
	return 0
}
