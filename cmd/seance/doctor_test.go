package main

import (
	"bytes"
	"database/sql"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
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
		ClaudeRoot: filepath.Join(root, "claude", "projects"),
		CodexRoot:  filepath.Join(root, "codex"),
		DataDir:    filepath.Join(root, "data"),
	}
	for _, d := range []string{c.ClaudeRoot, c.CodexRoot, c.DataDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(root, "claude"))
	t.Setenv("CODEX_HOME", c.CodexRoot)
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	writeDoctorReport(t, c, backup.Report{Warnings: []string{}, FinishedAt: doctorNow.Add(-time.Minute)})
	db, err := index.Open(filepath.Join(c.DataDir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	setLaunchd(t, "", nil)
	return c
}

func setLaunchd(t *testing.T, out string, err error) {
	t.Helper()
	old := launchctlPrint
	launchctlPrint = func() (string, error) { return out, err }
	t.Cleanup(func() { launchctlPrint = old })
}

func writeDoctorReport(t *testing.T, c source.Config, r backup.Report) {
	t.Helper()
	if err := saveReport(c.DataDir, syncReport{Report: r}); err != nil {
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
	t.Setenv("CODEX_HOME", c.CodexRoot)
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
	codex := c.BackupPath(source.Codex, "sessions/c")
	if err := os.MkdirAll(filepath.Dir(codex), 0o755); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(codex, make([]byte, 1000), 0o644)
	ch := findCheck(t, doctorChecks(c, doctorNow), "backup size")
	if !ch.OK || !strings.Contains(ch.Detail, "2234 bytes") {
		t.Errorf("got %+v", ch)
	}
}

// symlinkBackups moves backups/<h> elsewhere and leaves a symlink in its place (#41).
func symlinkBackups(t *testing.T, c source.Config, h source.Harness) {
	t.Helper()
	link := c.BackupPath(h, "")
	real := filepath.Join(t.TempDir(), string(h)+"-backups")
	if err := os.Rename(link, real); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
}

func TestDoctor_BackupSizeSymlinkedHarnessDir(t *testing.T) {
	c := doctorSetup(t)
	p := c.BackupPath(source.Claude, "-Users-me-app/a.jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, make([]byte, 1234), 0o644); err != nil {
		t.Fatal(err)
	}
	symlinkBackups(t, c, source.Claude)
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
	setLaunchd(t, "", errors.New("not loaded"))
	cs := doctorChecks(c, doctorNow)
	for _, n := range []string{"config.json", "launchd"} {
		if findCheck(t, cs, n).OK {
			t.Errorf("%s OK", n)
		}
	}
}

func ageCheck(t *testing.T, c source.Config, finished time.Time) check {
	t.Helper()
	writeDoctorReport(t, c, backup.Report{Warnings: []string{}, FinishedAt: finished})
	return findCheck(t, doctorChecks(c, doctorNow), "last sync within")
}

func TestDoctor_FifteenMinuteBoundary(t *testing.T) {
	c := doctorSetup(t)
	if ch := ageCheck(t, c, doctorNow.Add(-15*time.Minute)); !ch.OK {
		t.Errorf("exactly 15m: %+v", ch)
	}
	if ch := ageCheck(t, c, doctorNow.Add(-15*time.Minute-time.Second)); ch.OK {
		t.Errorf("15m1s: %+v", ch)
	}
}

func TestDoctor_FutureSync(t *testing.T) {
	c := doctorSetup(t)
	if ch := ageCheck(t, c, doctorNow.Add(time.Minute)); !ch.OK {
		t.Errorf("1m ahead should be tolerated: %+v", ch)
	}
	ch := ageCheck(t, c, doctorNow.Add(time.Minute+time.Second))
	if ch.OK || !strings.Contains(ch.Detail, "future") {
		t.Errorf("got %+v", ch)
	}
}

func TestDoctor_DataDirWritable(t *testing.T) {
	c := doctorSetup(t)
	if ch := findCheck(t, doctorChecks(c, doctorNow), "writable"); !ch.OK {
		t.Errorf("got %+v", ch)
	}
	if left, _ := filepath.Glob(filepath.Join(c.DataDir, ".doctor-*")); len(left) != 0 {
		t.Errorf("temp file left behind: %v", left)
	}
	c.DataDir = filepath.Join(t.TempDir(), "absent")
	if ch := findCheck(t, doctorChecks(c, doctorNow), "writable"); ch.OK {
		t.Errorf("missing dir reported writable: %+v", ch)
	}
}

func TestDoctor_StateDBUnopenable(t *testing.T) {
	c := doctorSetup(t)
	db := filepath.Join(c.DataDir, "state.db")
	for _, s := range []string{"", "-wal", "-shm"} {
		os.Remove(db + s)
	}
	if err := os.Mkdir(db, 0o755); err != nil {
		t.Fatal(err)
	}
	if ch := findCheck(t, doctorChecks(c, doctorNow), "drift"); ch.OK {
		t.Errorf("got %+v", ch)
	}
}

func TestDoctor_DriftWarning(t *testing.T) {
	c := doctorSetup(t)
	rel := "sessions/2026/01/02/rollout-2026-01-02T01-00-00-T9.jsonl"
	p := c.BackupPath(source.Codex, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	meta := `{"timestamp":"2026-01-02T01:00:00Z","type":"session_meta","payload":{"id":"T9","timestamp":"2026-01-02T01:00:00Z","cwd":"/Users/me/app","history_mode":"paginated"}}` + "\n"
	if err := os.WriteFile(p, []byte(meta), 0o644); err != nil {
		t.Fatal(err)
	}
	h, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: filepath.Join(c.CodexRoot, "thread_history_1.sqlite")}).String())
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{`CREATE TABLE thread_items (thread_id TEXT, item_id TEXT)`, `INSERT INTO thread_items VALUES ('T9','a')`} {
		if _, err := h.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
	h.Close()
	db, err := index.Open(filepath.Join(c.DataDir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Update(c, io.Discard); err != nil {
		t.Fatal(err)
	}
	db.Close()
	ch := findCheck(t, doctorChecks(c, doctorNow), "drift")
	if ch.OK || !strings.Contains(ch.Detail, "1 warning;") || !strings.Contains(ch.Detail, "T9") {
		t.Errorf("got %+v", ch)
	}
}

func TestPrintChecks(t *testing.T) {
	var b bytes.Buffer
	if code := printChecks(&b, []check{{"a", true, "fine"}}); code != 0 || b.String() != "✓ a — fine\n" {
		t.Errorf("code=%d out=%q", code, b.String())
	}
	b.Reset()
	if code := printChecks(&b, []check{{"a", true, "fine"}, {"b", false, "bad"}}); code != 1 || b.String() != "✓ a — fine\n✗ b — bad\n" {
		t.Errorf("code=%d out=%q", code, b.String())
	}
}

func TestRunDoctor_ExitCode(t *testing.T) {
	homeConfig(t) // nothing synced yet: last sync and drift checks fail
	setLaunchd(t, "", nil)
	if code := runDoctor(nil); code != 1 {
		t.Errorf("runDoctor = %d, want 1", code)
	}
}

func TestDoctor_BackupSizePartial(t *testing.T) {
	c := doctorSetup(t)
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir := filepath.Join(c.DataDir, "backups", "claude")
	locked := filepath.Join(dir, "locked")
	os.MkdirAll(locked, 0o755)
	os.WriteFile(filepath.Join(dir, "a"), make([]byte, 10), 0o644)
	os.WriteFile(filepath.Join(locked, "b"), make([]byte, 5), 0o644)
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o755) })
	ch := findCheck(t, doctorChecks(c, doctorNow), "backup size")
	if !ch.OK || !strings.Contains(ch.Detail, "10 bytes") || !strings.Contains(ch.Detail, "partial:") {
		t.Errorf("got %+v", ch)
	}
}

func TestDoctor_RootMissingButBackupsExist(t *testing.T) {
	c := doctorSetup(t)
	c.CodexRoot = filepath.Join(t.TempDir(), "absent")
	t.Setenv("CODEX_HOME", c.CodexRoot)
	p := c.BackupPath(source.Codex, "sessions/x.jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	ch := findCheck(t, doctorChecks(c, doctorNow), "codex root")
	if ch.OK || !strings.Contains(ch.Detail, "root missing but backups exist; re-run seance install") {
		t.Errorf("got %+v", ch)
	}
}

func TestDoctor_RootMissingButSymlinkedBackupsExist(t *testing.T) {
	c := doctorSetup(t)
	c.CodexRoot = filepath.Join(t.TempDir(), "absent")
	t.Setenv("CODEX_HOME", c.CodexRoot)
	p := c.BackupPath(source.Codex, "sessions/x.jsonl")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	symlinkBackups(t, c, source.Codex)
	ch := findCheck(t, doctorChecks(c, doctorNow), "codex root")
	if ch.OK || !strings.Contains(ch.Detail, "root missing but backups exist") {
		t.Errorf("got %+v", ch)
	}
}

func TestDoctor_RootDiffersFromEnv(t *testing.T) {
	c := doctorSetup(t)
	other := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", other)
	ch := findCheck(t, doctorChecks(c, doctorNow), "claude root")
	if ch.OK || !strings.Contains(ch.Detail, "differs from current environment ("+filepath.Join(other, "projects")+"); re-run seance install") {
		t.Errorf("got %+v", ch)
	}
}

func TestDoctor_Launchd(t *testing.T) {
	c := doctorSetup(t)
	exe := filepath.Join(t.TempDir(), "seance")
	os.WriteFile(exe, nil, 0o755)
	gone := filepath.Join(t.TempDir(), "gone")
	cases := []struct {
		name, out string
		err       error
		ok        bool
		detail    string
	}{
		{"ok", "\tprogram = " + exe + "\n\tlast exit code = 0\n", nil, true, ""},
		{"never ran", "\tprogram = " + exe + "\n\tlast exit code = (never exited)\n", nil, true, ""},
		{"no exit line", "\tprogram = " + exe + "\n", nil, true, ""},
		{"program gone", "\tprogram = " + gone + "\n", nil, false, "program " + gone + " not found; re-run seance install"},
		{"bad exit", "\tprogram = " + exe + "\n\tlast exit code = 3\n", nil, false, "last run exited 3; see " + filepath.Join(c.DataDir, "logs", "sync.log")},
		{"not registered", "", errors.New("exit 113"), false, "not registered; run seance install"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			setLaunchd(t, tc.out, tc.err)
			ch := findCheck(t, doctorChecks(c, doctorNow), "launchd")
			if ch.OK != tc.ok || (tc.detail != "" && !strings.Contains(ch.Detail, tc.detail)) {
				t.Errorf("got %+v", ch)
			}
		})
	}
}

func TestDoctor_StaleReportContext(t *testing.T) {
	c := doctorSetup(t)
	writeDoctorReport(t, c, backup.Report{Warnings: []string{}, FinishedAt: doctorNow.Add(-20 * time.Minute)})
	cs := doctorChecks(c, doctorNow)
	logHint := "see " + filepath.Join(c.DataDir, "logs", "sync.log")
	if ch := findCheck(t, cs, "last sync within"); !strings.Contains(ch.Detail, logHint) {
		t.Errorf("age: %+v", ch)
	}
	for _, n := range []string{"last sync errors", "backup warnings"} {
		if ch := findCheck(t, cs, n); !strings.Contains(ch.Detail, "(from a report 20m0s old)") {
			t.Errorf("%s: %+v", n, ch)
		}
	}
}

func TestDoctor_ErrorsHintAndPlural(t *testing.T) {
	c := doctorSetup(t)
	writeDoctorReport(t, c, backup.Report{Errors: 1, Warnings: []string{"w"}, FinishedAt: doctorNow})
	cs := doctorChecks(c, doctorNow)
	e := findCheck(t, cs, "last sync errors")
	if !strings.Contains(e.Detail, "1 error;") || !strings.Contains(e.Detail, "see "+filepath.Join(c.DataDir, "logs", "sync.log")) {
		t.Errorf("errors: %+v", e)
	}
	if w := findCheck(t, cs, "backup warnings"); !strings.Contains(w.Detail, "1 warning;") {
		t.Errorf("warnings: %+v", w)
	}
}

func TestDoctor_NoReportMessages(t *testing.T) {
	c := doctorSetup(t)
	os.Remove(filepath.Join(c.DataDir, "last_sync.json"))
	cs := doctorChecks(c, doctorNow)
	if ch := findCheck(t, cs, "last sync within"); ch.Detail != "no sync yet; run seance sync" {
		t.Errorf("age: %+v", ch)
	}
	for _, n := range []string{"last sync errors", "backup warnings"} {
		if ch := findCheck(t, cs, n); ch.Detail != "no sync report" {
			t.Errorf("%s: %+v", n, ch)
		}
	}
}

func TestDoctor_ZeroFinishedAt(t *testing.T) {
	c := doctorSetup(t)
	ch := ageCheck(t, c, time.Time{})
	if ch.OK || ch.Detail != "no sync yet; run seance sync" {
		t.Errorf("got %+v", ch)
	}
}

func TestDoctor_IndexOutcome(t *testing.T) {
	for _, tc := range []struct {
		name string
		r    syncReport
		ok   bool
		want string
	}{
		{"ok", syncReport{}, true, "ok"},
		{"failed", syncReport{IndexError: "disk I/O error"}, false, "disk I/O error; run seance reindex"},
		{"unreadable", syncReport{IndexUnreadable: 3}, false, "3 backups unreadable; see "},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := doctorSetup(t)
			tc.r.Report = backup.Report{Warnings: []string{}, FinishedAt: doctorNow}
			if err := saveReport(c.DataDir, tc.r); err != nil {
				t.Fatal(err)
			}
			ch := findCheck(t, doctorChecks(c, doctorNow), "index")
			if ch.OK != tc.ok || !strings.Contains(ch.Detail, tc.want) {
				t.Errorf("got %+v", ch)
			}
		})
	}
}

func TestDoctor_RootNotADirectory(t *testing.T) {
	c := doctorSetup(t)
	if err := os.RemoveAll(c.CodexRoot); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(c.CodexRoot, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	ch := findCheck(t, doctorChecks(c, doctorNow), "codex root")
	if ch.OK || !strings.Contains(ch.Detail, "not a directory") {
		t.Errorf("got %+v", ch)
	}
}

func TestDoctor_DriftCheckFailed(t *testing.T) {
	c := doctorSetup(t)
	rel := "sessions/2026/01/02/rollout-2026-01-02T01-00-00-T9.jsonl"
	p := c.BackupPath(source.Codex, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	meta := `{"timestamp":"2026-01-02T01:00:00Z","type":"session_meta","payload":{"id":"T9","timestamp":"2026-01-02T01:00:00Z","cwd":"/Users/me/app","history_mode":"paginated"}}` + "\n"
	if err := os.WriteFile(p, []byte(meta), 0o644); err != nil {
		t.Fatal(err)
	}
	h, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: filepath.Join(c.CodexRoot, "thread_history_1.sqlite")}).String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.Exec(`CREATE TABLE other (x)`); err != nil { // Codex changed its schema
		t.Fatal(err)
	}
	h.Close()
	db, err := index.Open(filepath.Join(c.DataDir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Update(c, io.Discard); err != nil {
		t.Fatal(err)
	}
	db.Close()
	ch := findCheck(t, doctorChecks(c, doctorNow), "drift")
	if ch.OK || !strings.Contains(ch.Detail, "codex drift check failed") {
		t.Errorf("got %+v", ch)
	}
}

func TestDoctor_StateDBUnchangedUnderWriteLock(t *testing.T) {
	c := doctorSetup(t)
	path := filepath.Join(c.DataDir, "state.db")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// A sync holding the write lock must not make doctor wait or fail: WAL readers do not block.
	w, err := index.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := w.Begin() // immediate: takes the write lock
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	ch := findCheck(t, doctorChecks(c, doctorNow), "drift")
	if !ch.OK || time.Since(start) > 2*time.Second {
		t.Errorf("drift under a held write lock: %+v after %s", ch, time.Since(start))
	}
	tx.Rollback()
	w.Close()
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, after) {
		t.Error("doctor changed state.db")
	}
}

func TestDoctor_CodexStateUnreadable(t *testing.T) {
	c := doctorSetup(t)
	if ch := findCheck(t, doctorChecks(c, doctorNow), "codex state"); !ch.OK {
		t.Fatalf("no DB: got %+v", ch)
	}
	h, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: filepath.Join(c.CodexRoot, "state_1.sqlite")}).String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := h.Exec(`CREATE TABLE other (x)`); err != nil { // Codex changed its schema
		t.Fatal(err)
	}
	h.Close()
	if ch := findCheck(t, doctorChecks(c, doctorNow), "codex state"); ch.OK || !strings.Contains(ch.Detail, "unreadable") {
		t.Errorf("got %+v", ch)
	}
}

func TestDoctor_MCPChecks(t *testing.T) {
	exe, err := resolvedExe()
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, out, want string
		found           bool
		err             error
	}{
		{"missing", "", "not installed", false, nil},
		{"get fails", "", "not registered; run seance install", true, errors.New("exit status 1")},
		{"no server", `No MCP server named "seance" found.`, "not registered", true, nil},
		{"ours", "seance:\n  Command: " + exe + "\n", "registered", true, nil},
		{"other", "Command: /elsewhere/seance\n", "registered with another command", true, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			oldLook, oldRun := lookPath, runCLI
			t.Cleanup(func() { lookPath, runCLI = oldLook, oldRun })
			lookPath = func(n string) (string, error) {
				if tc.found {
					return "/bin/" + n, nil
				}
				return "", errors.New("not found")
			}
			runCLI = func(_ string, args ...string) (string, error) {
				if !slices.Equal(args, []string{"mcp", "get", "seance"}) {
					t.Errorf("args = %q", args)
				}
				return tc.out, tc.err
			}
			cs := mcpChecks()
			if len(cs) != 2 {
				t.Fatalf("got %d checks, want 2", len(cs))
			}
			for _, ch := range cs {
				if !ch.OK || !strings.HasPrefix(ch.Detail, tc.want) {
					t.Errorf("%s = %+v, want OK with detail %q", ch.Name, ch, tc.want)
				}
				if tc.want == "registered" && ch.Detail != "registered" {
					t.Errorf("%s detail = %q", ch.Name, ch.Detail)
				}
			}
		})
	}
	cs := doctorChecks(doctorSetup(t), doctorNow)
	findCheck(t, cs, "mcp: claude")
	findCheck(t, cs, "mcp: codex")
}

func TestDoctor_MCPChecksExactPathAndUnknownExe(t *testing.T) {
	exe, err := resolvedExe()
	if err != nil {
		t.Fatal(err)
	}
	oldLook, oldRun := lookPath, runCLI
	t.Cleanup(func() { lookPath, runCLI = oldLook, oldRun })
	lookPath = func(n string) (string, error) { return "/bin/" + n, nil }
	runCLI = func(string, ...string) (string, error) { return "Command: " + exe + "-dev\n", nil }
	if d := mcpChecks()[0].Detail; !strings.HasPrefix(d, "registered with another command") {
		t.Errorf("prefix-sharing path: %q", d)
	}
}

func TestDoctor_MCPChecksUnknownExe(t *testing.T) {
	oldLook, oldRun, oldExe := lookPath, runCLI, resolvedExe
	t.Cleanup(func() { lookPath, runCLI, resolvedExe = oldLook, oldRun, oldExe })
	lookPath = func(n string) (string, error) { return "/bin/" + n, nil }
	runCLI = func(string, ...string) (string, error) { return "Command: /anywhere/seance\n", nil }
	resolvedExe = func() (string, error) { return "", errors.New("boom") }
	if d := mcpChecks()[0].Detail; d != "registered (current binary unknown)" {
		t.Errorf("detail = %q", d)
	}
}
