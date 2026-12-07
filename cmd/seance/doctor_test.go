package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ksj000625/seance/internal/backup"
	"github.com/ksj000625/seance/internal/index"
	"github.com/ksj000625/seance/internal/source"
)

var doctorNow = time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)

// doctorSetup builds a healthy synthetic config: both roots exist, config.json, a fresh report, state.db, launchd ok.
func doctorSetup(t *testing.T) source.Config {
	t.Helper()
	root := t.TempDir()
	c := source.Config{
		ClaudeRoot: filepath.Join(root, "claude"),
		CodexRoot:  filepath.Join(root, "codex"),
		DataDir:    filepath.Join(root, "data"),
	}
	for _, d := range []string{c.ClaudeRoot, c.CodexRoot, c.DataDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	writeDoctorReport(t, c, backup.Report{Warnings: []string{}, FinishedAt: doctorNow.Add(-time.Minute)})
	db, err := index.Open(filepath.Join(c.DataDir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	old := launchctlPrint
	launchctlPrint = func() error { return nil }
	t.Cleanup(func() { launchctlPrint = old })
	return c
}

func writeDoctorReport(t *testing.T, c source.Config, r backup.Report) {
	t.Helper()
	if err := saveReport(c.DataDir, r); err != nil {
		t.Fatal(err)
	}
}

func findCheck(t *testing.T, cs []check, sub string) check {
	t.Helper()
	for _, c := range cs {
		if strings.Contains(c.Name, sub) {
			return c
		}
	}
	t.Fatalf("no check containing %q in %+v", sub, cs)
	return check{}
}

func TestDoctor_AllOK(t *testing.T) {
	c := doctorSetup(t)
	for _, ch := range doctorChecks(c, doctorNow) {
		if !ch.OK {
			t.Errorf("%s failed: %s", ch.Name, ch.Detail)
		}
	}
}

func TestDoctor_StaleSync(t *testing.T) {
	c := doctorSetup(t)
	writeDoctorReport(t, c, backup.Report{Warnings: []string{}, FinishedAt: doctorNow.Add(-20 * time.Minute)})
	if ch := findCheck(t, doctorChecks(c, doctorNow), "last sync within"); ch.OK {
		t.Errorf("stale sync reported OK: %+v", ch)
	}
}

func TestDoctor_NoReport(t *testing.T) {
	c := doctorSetup(t)
	os.Remove(filepath.Join(c.DataDir, "last_sync.json"))
	cs := doctorChecks(c, doctorNow)
	for _, n := range []string{"last sync within", "last sync errors", "backup warnings"} {
		if ch := findCheck(t, cs, n); ch.OK {
			t.Errorf("%s OK without last_sync.json", n)
		}
	}
}

func TestDoctor_MissingCodexIsOK(t *testing.T) {
	c := doctorSetup(t)
	c.CodexRoot = filepath.Join(t.TempDir(), "absent")
	ch := findCheck(t, doctorChecks(c, doctorNow), "codex root")
	if !ch.OK || !strings.Contains(ch.Detail, "not used") {
		t.Errorf("got %+v", ch)
	}
}

func TestDoctor_Warnings(t *testing.T) {
	c := doctorSetup(t)
	writeDoctorReport(t, c, backup.Report{Warnings: []string{"disk low"}, FinishedAt: doctorNow})
	if ch := findCheck(t, doctorChecks(c, doctorNow), "backup warnings"); ch.OK {
		t.Errorf("warning reported OK: %+v", ch)
	}
}

func TestDoctor_SyncErrors(t *testing.T) {
	c := doctorSetup(t)
	writeDoctorReport(t, c, backup.Report{Errors: 2, Warnings: []string{}, FinishedAt: doctorNow})
	if ch := findCheck(t, doctorChecks(c, doctorNow), "last sync errors"); ch.OK {
		t.Errorf("errors reported OK: %+v", ch)
	}
}

func TestDoctor_BackupSize(t *testing.T) {
	c := doctorSetup(t)
	dir := filepath.Join(c.DataDir, "backups", "claude")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "a"), make([]byte, 1000), 0o644)
	os.WriteFile(filepath.Join(dir, "b"), make([]byte, 234), 0o644)
	ch := findCheck(t, doctorChecks(c, doctorNow), "backup size")
	if !ch.OK || !strings.Contains(ch.Detail, "1234 bytes") {
		t.Errorf("got %+v", ch)
	}
}

func TestDoctor_NoStateDB(t *testing.T) {
	c := doctorSetup(t)
	db := filepath.Join(c.DataDir, "state.db")
	for _, s := range []string{"", "-wal", "-shm"} {
		os.Remove(db + s)
	}
	ch := findCheck(t, doctorChecks(c, doctorNow), "drift")
	if ch.OK || !strings.Contains(ch.Detail, "no index yet") {
		t.Errorf("got %+v", ch)
	}
	if _, err := os.Stat(db); !os.IsNotExist(err) {
		t.Errorf("doctor created state.db: %v", err)
	}
}

func TestDoctor_NoConfigAndLaunchd(t *testing.T) {
	c := doctorSetup(t)
	os.Remove(filepath.Join(c.DataDir, "config.json"))
	launchctlPrint = func() error { return errors.New("not loaded") }
	cs := doctorChecks(c, doctorNow)
	for _, n := range []string{"config.json", "launchd"} {
		if findCheck(t, cs, n).OK {
			t.Errorf("%s OK", n)
		}
	}
}
