package main

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"github.com/ksj000625/seance/internal/backup"
	"github.com/ksj000625/seance/internal/index"
	"github.com/ksj000625/seance/internal/source"
)

// maxSyncAge is how stale last_sync.json may be; launchd syncs every 5 minutes.
const maxSyncAge = 15 * time.Minute

// launchctlPrint is a variable so tests can replace it.
var launchctlPrint = func() error {
	return exec.Command("launchctl", "print", domain()+"/"+launchdLabel).Run()
}

type check struct {
	Name   string
	OK     bool
	Detail string
}

func rootCheck(name, path string) check {
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return check{name, true, "not found (tool not used)"}
		}
		return check{name, false, err.Error()}
	}
	return check{name, true, path}
}

func writableCheck(dir string) check {
	f, err := os.CreateTemp(dir, ".doctor-")
	if err != nil {
		return check{"data dir writable", false, err.Error()}
	}
	f.Close()
	os.Remove(f.Name())
	return check{"data dir writable", true, dir}
}

func backupSize(dir string) (int64, error) {
	var n int64
	err := filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		if d.Type().IsRegular() {
			info, err := d.Info()
			if err != nil {
				return err
			}
			n += info.Size()
		}
		return nil
	})
	return n, err
}

func humanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp])
}

func driftCheck(c source.Config) check {
	const name = "codex drift"
	path := filepath.Join(c.DataDir, "state.db")
	if _, err := os.Stat(path); err != nil {
		if os.IsNotExist(err) {
			return check{name, false, "no index yet; run seance sync"}
		}
		return check{name, false, err.Error()}
	}
	db, err := index.Open(path)
	if err != nil {
		return check{name, false, err.Error()}
	}
	defer db.Close()
	w, err := db.Warnings(c)
	if err != nil {
		return check{name, false, err.Error()}
	}
	if len(w) > 0 {
		return check{name, false, fmt.Sprintf("%d warnings; first: %s", len(w), w[0])}
	}
	return check{name, true, "none"}
}

func doctorChecks(c source.Config, now time.Time) []check {
	cfg := check{"config.json", true, filepath.Join(c.DataDir, "config.json")}
	if _, err := os.Stat(cfg.Detail); err != nil {
		cfg.OK, cfg.Detail = false, "missing; run seance install"
	}
	ld := check{"launchd registered", true, launchdLabel}
	if err := launchctlPrint(); err != nil {
		ld.OK, ld.Detail = false, fmt.Sprintf("%s not loaded: %v", launchdLabel, err)
	}

	age := check{"last sync within 15m", false, ""}
	errs := check{"last sync errors", false, ""}
	warn := check{"backup warnings", false, ""}
	var r backup.Report
	b, err := os.ReadFile(filepath.Join(c.DataDir, "last_sync.json"))
	if err == nil {
		err = json.Unmarshal(b, &r)
	}
	if err != nil {
		age.Detail, errs.Detail, warn.Detail = "last_sync.json: "+err.Error(), "no last sync report", "no last sync report"
	} else {
		d := now.Sub(r.FinishedAt)
		age.OK, age.Detail = d <= maxSyncAge, fmt.Sprintf("finished %s ago", d.Round(time.Second))
		errs.OK, errs.Detail = r.Errors == 0, fmt.Sprintf("%d errors", r.Errors)
		warn.OK, warn.Detail = len(r.Warnings) == 0, fmt.Sprintf("%d warnings", len(r.Warnings))
		if len(r.Warnings) > 0 {
			warn.Detail += "; first: " + r.Warnings[0]
		}
	}

	size := check{"backup size", true, ""}
	n, err := backupSize(filepath.Join(c.DataDir, "backups"))
	if err != nil {
		size.OK, size.Detail = false, err.Error()
	} else {
		size.Detail = fmt.Sprintf("%s (%d bytes)", humanSize(n), n)
	}

	return []check{
		cfg,
		rootCheck("claude root", c.ClaudeRoot),
		rootCheck("codex root", c.CodexRoot),
		writableCheck(c.DataDir),
		ld, age, errs, warn, size,
		driftCheck(c),
	}
}

func runDoctor(args []string) int {
	c, err := loadConfig()
	if err != nil {
		fmt.Fprintln(os.Stderr, "doctor:", err)
		return 1
	}
	code := 0
	for _, ch := range doctorChecks(c, time.Now()) {
		mark := "✓"
		if !ch.OK {
			mark, code = "✗", 1
		}
		fmt.Printf("%s %s — %s\n", mark, ch.Name, ch.Detail)
	}
	return code
}
