package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ksj000625/seance/internal/source"
)

// homeConfig points HOME and the source roots at a temp dir and returns the resulting config.
func homeConfig(t *testing.T) source.Config {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, "claude"))
	t.Setenv("CODEX_HOME", filepath.Join(home, "codex"))
	c, err := source.DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestRunSync_IndexFailureKeepsExitZero(t *testing.T) {
	c := homeConfig(t)
	// A directory where state.db should be makes index.Open fail.
	if err := os.MkdirAll(filepath.Join(c.DataDir, "state.db"), 0o755); err != nil {
		t.Fatal(err)
	}
	if code := runSync(nil); code != 0 {
		t.Errorf("runSync = %d, want 0", code)
	}
	b, err := os.ReadFile(filepath.Join(c.DataDir, "last_sync.json"))
	var r syncReport
	if err == nil {
		err = json.Unmarshal(b, &r)
	}
	if err != nil || r.IndexError == "" {
		t.Errorf("last_sync.json: IndexError=%q err=%v", r.IndexError, err)
	}
	if code := runReindex(nil); code != 1 {
		t.Errorf("runReindex = %d, want 1", code)
	}
}

func TestRunSync_RecordsUnreadableBackups(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores file permissions")
	}
	c := homeConfig(t)
	p := c.BackupPath(source.Claude, "-Users-me-app/11111111-1111-4111-8111-111111111111.jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("{}\n"), 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(p, 0o644) })
	if code := runSync(nil); code != 0 {
		t.Fatalf("runSync = %d", code)
	}
	b, err := os.ReadFile(filepath.Join(c.DataDir, "last_sync.json"))
	var r syncReport
	if err == nil {
		err = json.Unmarshal(b, &r)
	}
	if err != nil || r.IndexUnreadable != 1 || r.IndexError != "" {
		t.Errorf("last_sync.json: %+v err=%v", r, err)
	}
}

func TestIndexBackups(t *testing.T) {
	c := homeConfig(t)
	rel := "-Users-me-app/11111111-1111-4111-8111-111111111111.jsonl"
	p := c.BackupPath(source.Claude, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	line := `{"type":"user","sessionId":"11111111-1111-4111-8111-111111111111","message":{"content":"hi"}}` + "\n"
	if err := os.WriteFile(p, []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}
	var out, log bytes.Buffer
	if _, err := indexBackups(c, true, &out, &log); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out.String(), "index: parsed=1 failed=0 in ") {
		t.Errorf("stdout = %q", out.String())
	}
}

func TestRotateLog(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "sync.log")
	rotateLog(log) // missing: nothing to do, no panic
	if err := os.WriteFile(log, []byte("small\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rotateLog(log)
	if b, err := os.ReadFile(log); err != nil || string(b) != "small\n" {
		t.Errorf("small log rotated: %q, %v", b, err)
	}
	// Exactly maxLogBytes is not over the limit.
	if err := os.WriteFile(log, bytes.Repeat([]byte("x"), maxLogBytes), 0o600); err != nil {
		t.Fatal(err)
	}
	rotateLog(log)
	if _, err := os.Stat(log + ".1"); !os.IsNotExist(err) {
		t.Errorf("log at the limit rotated: %v", err)
	}
	big := bytes.Repeat([]byte("x"), maxLogBytes+1)
	if err := os.WriteFile(log+".1", []byte("old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(log, big, 0o600); err != nil {
		t.Fatal(err)
	}
	rotateLog(log)
	if _, err := os.Stat(log); !os.IsNotExist(err) {
		t.Errorf("big log still in place: %v", err)
	}
	if b, err := os.ReadFile(log + ".1"); err != nil || !bytes.Equal(b, big) {
		t.Errorf(".1 is not the rotated log: %d bytes, %v", len(b), err)
	}
}
