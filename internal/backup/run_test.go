package backup

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/ksj000625/seance/internal/source"
)

// runFixture builds a config with one claude and one codex session.
func runFixture(t *testing.T) source.Config {
	t.Helper()
	root := t.TempDir()
	c := source.Config{
		ClaudeRoot: filepath.Join(root, "claude", "projects"),
		CodexRoot:  filepath.Join(root, "codex"),
		DataDir:    filepath.Join(root, "data"),
	}
	write2(t, filepath.Join(c.ClaudeRoot, "-Users-me-app", "a.jsonl"), "{\"claude\":1}\n")
	write2(t, filepath.Join(c.CodexRoot, "sessions", "2026", "11", "12", "rollout-x.jsonl"), "{\"codex\":1}\n")
	return c
}

func write2(t *testing.T, path, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, path, []byte(s))
}

func TestRun_BacksUpBoth(t *testing.T) {
	c := runFixture(t)
	r, err := Run(c, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	if r.Files != 2 || r.Copied != 2 || r.Errors != 0 || len(r.Warnings) != 0 {
		t.Fatalf("report = %+v", r)
	}
	if r.StartedAt.IsZero() || r.FinishedAt.Before(r.StartedAt) {
		t.Fatalf("bad times: %+v", r)
	}
	for p, want := range map[string]string{
		c.BackupPath(source.Claude, "-Users-me-app/a.jsonl"):              "{\"claude\":1}\n",
		c.BackupPath(source.Codex, "sessions/2026/11/12/rollout-x.jsonl"): "{\"codex\":1}\n",
	} {
		if got := string(read(t, p)); got != want {
			t.Errorf("%s = %q, want %q", p, got, want)
		}
	}
}

func TestRun_MissingRoot(t *testing.T) {
	c := runFixture(t)
	c.CodexRoot = filepath.Join(t.TempDir(), "nope")
	r, err := Run(c, &bytes.Buffer{})
	if err != nil || r.Copied != 1 || r.Errors != 0 {
		t.Fatalf("r=%+v err=%v", r, err)
	}
}

func TestRun_FileErrorContinues(t *testing.T) {
	c := runFixture(t)
	bad := filepath.Join(c.ClaudeRoot, "-Users-me-app", "a.jsonl")
	if err := os.Chmod(bad, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(bad, 0o600) }) // best effort so TempDir cleanup works
	var log bytes.Buffer
	r, err := Run(c, &log)
	if err != nil {
		t.Fatal(err)
	}
	if r.Errors != 1 || r.Copied != 1 || !strings.Contains(log.String(), "a.jsonl") {
		t.Fatalf("r=%+v log=%q", r, log.String())
	}
}

func TestRun_Locked(t *testing.T) {
	c := runFixture(t)
	if err := os.MkdirAll(filepath.Join(c.DataDir, "backups"), 0o700); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(c.DataDir, "backups", ".lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	if _, err := Run(c, &bytes.Buffer{}); !errors.Is(err, ErrLocked) {
		t.Fatalf("err = %v, want ErrLocked", err)
	}
}

func TestRun_GenerationWarning(t *testing.T) {
	c := runFixture(t)
	src := filepath.Join(c.ClaudeRoot, "-Users-me-app", "a.jsonl")
	var last Report
	for i := 12; i >= 1; i-- { // each run shrinks the source, so each run adds a generation
		write(t, src, bytes.Repeat([]byte("x"), 100+i))
		var err error
		if last, err = Run(c, &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
	}
	want := c.BackupPath(source.Claude, "-Users-me-app/a.jsonl")
	if len(last.Warnings) != 1 || !strings.Contains(last.Warnings[0], want) {
		t.Fatalf("warnings = %v, want one mentioning %s", last.Warnings, want)
	}
}

func TestRun_FreeSpaceWarning(t *testing.T) {
	old := warnFreeBytes
	warnFreeBytes = 1 << 62
	t.Cleanup(func() { warnFreeBytes = old })
	r, err := Run(runFixture(t), &bytes.Buffer{})
	if err != nil || r.Copied != 2 || len(r.Warnings) != 1 || !strings.Contains(r.Warnings[0], "free") {
		t.Fatalf("r=%+v err=%v", r, err)
	}
}

func TestRun_LowDiskSkips(t *testing.T) {
	old := minFreeBytes
	minFreeBytes = 1 << 62
	t.Cleanup(func() { minFreeBytes = old })
	r, err := Run(runFixture(t), &bytes.Buffer{})
	if err != nil || r.Skipped != 2 || r.Errors != 0 || len(r.Warnings) != 1 || !strings.Contains(r.Warnings[0], "2") {
		t.Fatalf("r=%+v err=%v", r, err)
	}
}

func TestRun_GenerationWarningBoundary(t *testing.T) {
	for _, tc := range []struct {
		plain, gz int
		warn      bool
	}{{10, 0, false}, {6, 5, true}, {0, 11, true}} {
		c := runFixture(t)
		dir := filepath.Join(c.DataDir, "backups", "claude", "-Users-me-app")
		for i := 0; i < tc.plain; i++ {
			write2(t, filepath.Join(dir, "a.jsonl.prev-20260101T000000-"+strconv.Itoa(i)), "x")
		}
		for i := 0; i < tc.gz; i++ {
			write2(t, filepath.Join(dir, "a.jsonl.gz.prev-20260101T000000-"+strconv.Itoa(i)), "x")
		}
		r, err := Run(c, &bytes.Buffer{})
		if err != nil {
			t.Fatal(err)
		}
		want := filepath.Join(dir, "a.jsonl")
		if tc.warn && (len(r.Warnings) != 1 || !strings.Contains(r.Warnings[0], want+" has")) {
			t.Errorf("plain=%d gz=%d: warnings = %v", tc.plain, tc.gz, r.Warnings)
		}
		if !tc.warn && len(r.Warnings) != 0 {
			t.Errorf("plain=%d gz=%d: warnings = %v", tc.plain, tc.gz, r.Warnings)
		}
	}
}
