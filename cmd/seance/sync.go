package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/ksj000625/seance/internal/backup"
	"github.com/ksj000625/seance/internal/source"
)

const maxLogBytes = 10 << 20

func runSync(args []string) int {
	def, err := source.DefaultConfig()
	if err != nil {
		fmt.Fprintln(os.Stderr, "sync:", err)
		return 1
	}
	c, err := source.LoadConfig(def.DataDir)
	if errors.Is(err, os.ErrNotExist) {
		c, err = def, nil
	}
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
	// Index update is added in Task 7.
	if err := saveReport(c.DataDir, r); err != nil {
		fmt.Fprintln(os.Stderr, "sync:", err)
		return 1
	}
	for _, w := range r.Warnings {
		fmt.Println("warning:", w)
	}
	fmt.Printf("sync: files=%d copied=%d compressed=%d appended=%d generations=%d skipped=%d errors=%d in %s\n",
		r.Files, r.Copied, r.Compressed, r.Appended, r.Generations, r.Skipped, r.Errors,
		r.FinishedAt.Sub(r.StartedAt).Round(time.Millisecond))
	return 0
}

// rotateLog renames path to path+".1" when it exceeds maxLogBytes, replacing an old ".1".
// Logs are not backup data. Failures are ignored: a log that cannot rotate must not stop a sync.
func rotateLog(path string) {
	if fi, err := os.Stat(path); err == nil && fi.Size() > maxLogBytes {
		os.Rename(path, path+".1")
	}
}

// saveReport writes last_sync.json through a temp file in the same directory, so readers never see a partial file.
func saveReport(dataDir string, r backup.Report) error {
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

func runReindex(args []string) int { return notImplemented("Task 7") }
