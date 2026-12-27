package restore

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ksj000625/seance/internal/index"
	"github.com/ksj000625/seance/internal/source"
)

const (
	uuid1   = "11111111-1111-4111-8111-111111111111"
	proj    = "-Users-me-app"
	mainRel = proj + "/" + uuid1 + ".jsonl"
	subA    = proj + "/" + uuid1 + "/subagents/agent-a.jsonl"
	subB    = proj + "/" + uuid1 + "/subagents/agent-b.jsonl"
	codexID = "33333333-3333-4333-8333-333333333333"
	codexR  = "sessions/2026/01/02/rollout-2026-01-02T01-00-00-" + codexID + ".jsonl"
)

func setup(t *testing.T) (source.Config, *index.DB) {
	t.Helper()
	base := t.TempDir()
	c := source.Config{
		ClaudeRoot: filepath.Join(base, "claude", "projects"),
		CodexRoot:  filepath.Join(base, "codex"),
		DataDir:    filepath.Join(base, "data dir"),
	}
	if err := os.MkdirAll(c.DataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := index.Open(filepath.Join(c.DataDir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return c, db
}

func claudeJSONL(text string) string {
	return `{"type":"user","sessionId":"` + uuid1 + `","cwd":"/Users/me/app","timestamp":"2026-01-02T01:00:00Z","message":{"role":"user","content":"` + text + `"}}` + "\n"
}

func gz(s string) string {
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	io.WriteString(w, s)
	w.Close()
	return b.String()
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// backed writes content at the source path and an old-dated backup copy, and returns the source path.
func backed(t *testing.T, c source.Config, h source.Harness, rel, content string) string {
	t.Helper()
	src := filepath.Join(c.Root(h), filepath.FromSlash(rel))
	write(t, src, content)
	bp := c.BackupPath(h, rel)
	write(t, bp, content)
	old := time.Now().Add(-90 * 24 * time.Hour)
	if err := os.Chtimes(bp, old, old); err != nil {
		t.Fatal(err)
	}
	return src
}

func update(t *testing.T, c source.Config, db *index.DB) {
	t.Helper()
	if _, err := db.Update(c, io.Discard); err != nil {
		t.Fatal(err)
	}
}

func remove(t *testing.T, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
}

// noTemp fails if any restore temp file is left under root.
func noTemp(t *testing.T, root string) {
	t.Helper()
	filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err == nil && strings.HasPrefix(d.Name(), ".seance-restore-") {
			t.Errorf("temp file left: %s", p)
		}
		return nil
	})
}

func has(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// claudeSession backs up a main session and subagents a and b, indexes them, and returns their source paths.
func claudeSession(t *testing.T, c source.Config, db *index.DB) (main, a, b string) {
	t.Helper()
	main = backed(t, c, source.Claude, mainRel, claudeJSONL("main question"))
	a = backed(t, c, source.Claude, subA, claudeJSONL("sub a"))
	b = backed(t, c, source.Claude, subB, claudeJSONL("sub b"))
	update(t, c, db)
	return main, a, b
}

func TestShellLine_Quoting(t *testing.T) {
	s := index.SessionRow{Harness: "claude", NativeID: uuid1, CWD: "/Users/me/my app/it's 한글"}
	want := `cd '/Users/me/my app/it'\''s 한글' && claude --resume ` + uuid1
	if got := ShellLine(s); got != want {
		t.Errorf("ShellLine = %q, want %q", got, want)
	}
	if got := strings.Join(Command(index.SessionRow{Harness: "codex", NativeID: codexID}), " "); got != "codex resume "+codexID {
		t.Errorf("codex Command = %q", got)
	}
}

func TestCanRestore(t *testing.T) {
	for _, tc := range []struct {
		s    index.SessionRow
		want bool
	}{
		{index.SessionRow{Harness: "claude"}, true},
		{index.SessionRow{Harness: "codex"}, codexRestoreSupported},
		{index.SessionRow{Harness: "claude", SourcePresent: true}, false},
		{index.SessionRow{Harness: "other"}, false},
	} {
		if got := CanRestore(tc.s); got != tc.want {
			t.Errorf("CanRestore(%+v) = %v, want %v", tc.s, got, tc.want)
		}
	}
}

func TestRestore_Claude(t *testing.T) {
	c, db := setup(t)
	main, a, b := claudeSession(t, c, db)
	remove(t, main, a, b)

	r, err := Restore(db, c, "claude:"+uuid1)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Restored) != 3 || len(r.Skipped) != 0 {
		t.Fatalf("Restored %v, Skipped %v", r.Restored, r.Skipped)
	}
	for rel, p := range map[string]string{mainRel: main, subA: a, subB: b} {
		if !has(r.Restored, p) {
			t.Errorf("%s not in Restored", p)
		}
		if read(t, p) != read(t, c.BackupPath(source.Claude, rel)) {
			t.Errorf("%s bytes differ from backup", p)
		}
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if time.Since(fi.ModTime()) > time.Minute {
			t.Errorf("%s mtime %v, want near now", p, fi.ModTime())
		}
		if fi.Mode().Perm() != 0o600 {
			t.Errorf("%s mode %v, want 0600", p, fi.Mode().Perm())
		}
	}
	s, err := db.Session("claude:" + uuid1)
	if err != nil {
		t.Fatal(err)
	}
	if r.ResumeLine != ShellLine(s) || !strings.Contains(r.ResumeLine, "claude --resume "+uuid1) {
		t.Errorf("ResumeLine = %q", r.ResumeLine)
	}
	noTemp(t, c.ClaudeRoot)
}

func TestRestore_RefusesWhenPresent(t *testing.T) {
	c, db := setup(t)
	main, _, _ := claudeSession(t, c, db)
	write(t, main, "LIVE")

	r, err := Restore(db, c, "claude:"+uuid1)
	if !errors.Is(err, ErrSourcePresent) {
		t.Fatalf("err = %v, want ErrSourcePresent", err)
	}
	if read(t, main) != "LIVE" {
		t.Error("source bytes changed")
	}
	if len(r.Restored)+len(r.Skipped)+len(r.Failed) != 0 {
		t.Errorf("r = %+v, want empty", r)
	}

	// A symlink at the main path counts as present, even a dangling one.
	remove(t, main)
	if err := os.Symlink(filepath.Join(c.ClaudeRoot, "nowhere"), main); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(db, c, "claude:"+uuid1); !errors.Is(err, ErrSourcePresent) {
		t.Fatalf("symlink: err = %v, want ErrSourcePresent", err)
	}
	noTemp(t, c.ClaudeRoot)
}

// #42: with the main file present, a restore fills only the missing subagent files.
func TestRestore_PresentMainFillsMissingChild(t *testing.T) {
	c, db := setup(t)
	main, a, b := claudeSession(t, c, db)
	remove(t, a)
	write(t, main, "LIVE")
	write(t, b, "KEEP")
	update(t, c, db)

	r, err := Restore(db, c, "claude:"+uuid1)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Restored) != 1 || r.Restored[0] != a || !has(r.Skipped, main) || !has(r.Skipped, b) {
		t.Errorf("Restored = %v, Skipped = %v; want [%s] and main, b", r.Restored, r.Skipped, a)
	}
	if read(t, main) != "LIVE" || read(t, b) != "KEEP" {
		t.Error("existing file changed")
	}
	if read(t, a) != read(t, c.BackupPath(source.Claude, subA)) {
		t.Error("restored child bytes differ from backup")
	}
	kids, err := db.Children("claude:" + uuid1)
	if err != nil || len(kids) != 2 {
		t.Fatalf("children = %v, %v", kids, err)
	}
	for _, k := range kids {
		if !k.SourcePresent {
			t.Errorf("child %s not marked present", k.Key)
		}
	}
	noTemp(t, c.ClaudeRoot)
}

// #42: a rerun after a failed subagent file fills it and leaves the restored files alone.
func TestRestore_RerunFillsFailedChild(t *testing.T) {
	c, db := setup(t)
	main, a, b := claudeSession(t, c, db)
	bp := c.BackupPath(source.Claude, subA)
	saved := read(t, bp)
	remove(t, main, a, b, bp) // no update: the index still lists the backup that is now gone
	if _, err := db.Exec(`UPDATE sessions SET source_present=0`); err != nil {
		t.Fatal(err)
	}

	r, err := Restore(db, c, "claude:"+uuid1)
	if err == nil || len(r.Failed) != 1 || r.Failed[0] != a || has(r.Restored, a) {
		t.Fatalf("first run: err = %v, r = %+v; want only %s failed", err, r, a)
	}
	before := map[string]os.FileInfo{}
	for _, p := range []string{main, b} {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		before[p] = fi
	}
	write(t, bp, saved)
	r, err = Restore(db, c, "claude:"+uuid1)
	if err != nil || len(r.Restored) != 1 || r.Restored[0] != a || len(r.Failed) != 0 {
		t.Fatalf("rerun: err = %v, r = %+v", err, r)
	}
	if read(t, a) != saved {
		t.Error("child bytes differ from backup")
	}
	for p, fi := range before {
		now, err := os.Stat(p)
		if err != nil || !os.SameFile(fi, now) || !now.ModTime().Equal(fi.ModTime()) {
			t.Errorf("%s touched by the rerun", p)
		}
	}
	kids, err := db.Children("claude:" + uuid1)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range append(kids, index.SessionRow{Key: "claude:" + uuid1}) {
		if s, err := db.Session(s.Key); err != nil || !s.SourcePresent {
			t.Errorf("not marked present after rerun: %+v, %v", s, err)
		}
	}
	noTemp(t, c.ClaudeRoot)
}

func TestRestore_SkipsExistingChild(t *testing.T) {
	c, db := setup(t)
	main, a, b := claudeSession(t, c, db)
	remove(t, main, a)
	write(t, b, "KEEP")

	r, err := Restore(db, c, "claude:"+uuid1)
	if err != nil {
		t.Fatal(err)
	}
	if !has(r.Restored, main) || !has(r.Restored, a) || len(r.Restored) != 2 {
		t.Errorf("Restored = %v", r.Restored)
	}
	if len(r.Skipped) != 1 || r.Skipped[0] != b {
		t.Errorf("Skipped = %v, want [%s]", r.Skipped, b)
	}
	if read(t, b) != "KEEP" {
		t.Error("existing child overwritten")
	}
}

func TestRestore_SkipsSymlinkChild(t *testing.T) {
	c, db := setup(t)
	main, a, b := claudeSession(t, c, db)
	remove(t, main, a, b)
	dest := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.Symlink(dest, a); err != nil { // dangling: Stat says missing, Lstat says present
		t.Fatal(err)
	}

	r, err := Restore(db, c, "claude:"+uuid1)
	if err != nil {
		t.Fatal(err)
	}
	if !has(r.Skipped, a) || has(r.Restored, a) {
		t.Errorf("Restored %v, Skipped %v; want %s skipped", r.Restored, r.Skipped, a)
	}
	if _, err := os.Lstat(dest); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("symlink destination was written: %v", err)
	}
	if fi, err := os.Lstat(a); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Errorf("symlink replaced: %v", err)
	}
}

func TestRestore_CreatesParentDirs(t *testing.T) {
	c, db := setup(t)
	main, a, b := claudeSession(t, c, db)
	if err := os.RemoveAll(filepath.Join(c.ClaudeRoot, proj)); err != nil {
		t.Fatal(err)
	}

	r, err := Restore(db, c, "claude:"+uuid1)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Restored) != 3 {
		t.Fatalf("Restored = %v", r.Restored)
	}
	for _, p := range []string{main, a, b} {
		if _, err := os.Stat(p); err != nil {
			t.Error(err)
		}
	}
	fi, err := os.Stat(filepath.Join(c.ClaudeRoot, proj))
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o700 {
		t.Errorf("new project dir mode %v, want 0700", fi.Mode().Perm())
	}
}

func TestRestore_RaceNoOverwrite(t *testing.T) {
	c, db := setup(t)
	main, a, b := claudeSession(t, c, db)
	remove(t, main, a, b)
	t.Cleanup(func() { beforeLink = func(string) {} })
	beforeLink = func(p string) {
		if p == main {
			write(t, main, "RACE")
		}
	}

	r, err := Restore(db, c, "claude:"+uuid1)
	if err != nil {
		t.Fatal(err)
	}
	if !has(r.Skipped, main) || has(r.Restored, main) {
		t.Errorf("Restored %v, Skipped %v; want main skipped", r.Restored, r.Skipped)
	}
	if read(t, main) != "RACE" {
		t.Error("file created before Link was overwritten")
	}
	noTemp(t, c.ClaudeRoot)
}

func TestRestore_GzBackup(t *testing.T) {
	c, db := setup(t)
	content := claudeJSONL("compressed")
	src := filepath.Join(c.ClaudeRoot, filepath.FromSlash(mainRel))
	write(t, src, content)
	write(t, c.BackupPath(source.Claude, mainRel+".gz"), gz(content))
	update(t, c, db)
	remove(t, src)

	r, err := Restore(db, c, "claude:"+uuid1)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Restored) != 1 || r.Restored[0] != src {
		t.Fatalf("Restored = %v, want [%s]", r.Restored, src)
	}
	if read(t, src) != content {
		t.Error("restored bytes are not the decompressed backup")
	}
	if _, err := os.Lstat(src + ".gz"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf(".gz file created at source: %v", err)
	}
}

// codexRestoreSupported is true (docs/measurements.md), so this verifies a successful Codex restore.
func TestRestore_Codex(t *testing.T) {
	c, db := setup(t)
	content := `{"timestamp":"2026-01-02T01:00:00Z","type":"session_meta","payload":{"id":"` + codexID + `","timestamp":"2026-01-02T01:00:00Z","cwd":"/Users/me/app"}}` + "\n"
	src := backed(t, c, source.Codex, codexR, content)
	update(t, c, db)
	remove(t, src)

	r, err := Restore(db, c, "codex:"+codexID)
	if !codexRestoreSupported {
		if !errors.Is(err, ErrUnsupported) {
			t.Fatalf("err = %v, want ErrUnsupported", err)
		}
		return
	}
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Restored) != 1 || r.Restored[0] != src || read(t, src) != content {
		t.Fatalf("Restored = %v", r.Restored)
	}
	if !strings.Contains(r.ResumeLine, "codex resume "+codexID) {
		t.Errorf("ResumeLine = %q", r.ResumeLine)
	}
}

func TestRestore_UnknownHarness(t *testing.T) {
	c, db := setup(t)
	main, _, _ := claudeSession(t, c, db)
	remove(t, main)
	if _, err := db.Exec(`UPDATE sessions SET harness='other' WHERE session_key=?`, "claude:"+uuid1); err != nil {
		t.Fatal(err)
	}
	if _, err := Restore(db, c, "claude:"+uuid1); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("err = %v, want ErrUnsupported", err)
	}
	if _, err := os.Lstat(main); !errors.Is(err, os.ErrNotExist) {
		t.Error("file written for unsupported harness")
	}
}

func TestRestore_NoTempLeftOnFailure(t *testing.T) {
	t.Run("backup missing", func(t *testing.T) {
		c, db := setup(t)
		main, a, b := claudeSession(t, c, db)
		remove(t, main, a, b, c.BackupPath(source.Claude, mainRel))
		if _, err := Restore(db, c, "claude:"+uuid1); err == nil {
			t.Fatal("want error when the backup cannot be opened")
		}
		if _, err := os.Lstat(main); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("target created: %v", err)
		}
		noTemp(t, c.ClaudeRoot)
	})
	t.Run("copy fails", func(t *testing.T) {
		c, db := setup(t)
		content := claudeJSONL("compressed")
		src := filepath.Join(c.ClaudeRoot, filepath.FromSlash(mainRel))
		write(t, src, content)
		bp := c.BackupPath(source.Claude, mainRel+".gz")
		write(t, bp, gz(content))
		update(t, c, db)
		remove(t, src)
		z := gz(content)
		write(t, bp, z[:len(z)-8]) // valid header, truncated trailer: fails mid-read
		if _, err := Restore(db, c, "claude:"+uuid1); err == nil {
			t.Fatal("want error on a truncated gzip backup")
		}
		if _, err := os.Lstat(src); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("target created: %v", err)
		}
		noTemp(t, c.ClaudeRoot)
	})
}

// M6: docs/measurements.md records CODEX_RESTORE = yes.
func TestCodexRestoreSupported(t *testing.T) {
	if !codexRestoreSupported {
		t.Error("codexRestoreSupported must be true per docs/measurements.md (CODEX_RESTORE)")
	}
}

// M3: ids outside [A-Za-z0-9._-] are quoted.
func TestShellLine_QuotesOddID(t *testing.T) {
	s := index.SessionRow{Harness: "claude", NativeID: "a b'c;rm"}
	if got, want := ShellLine(s), `claude --resume 'a b'\''c;rm'`; got != want {
		t.Errorf("ShellLine = %q, want %q", got, want)
	}
}

func codexSession(t *testing.T, c source.Config, db *index.DB) string {
	t.Helper()
	content := `{"timestamp":"2026-01-02T01:00:00Z","type":"session_meta","payload":{"id":"` + codexID + `","timestamp":"2026-01-02T01:00:00Z","cwd":"/Users/me/app"}}` + "\n"
	src := backed(t, c, source.Codex, codexR, content)
	update(t, c, db)
	return src
}

// I1: a Codex rollout that lives on as archived or compressed is still present.
func TestRestore_CodexAlternatePathsPresent(t *testing.T) {
	for name, alt := range map[string]func(src string, c source.Config) string{
		"archived": func(src string, c source.Config) string {
			return filepath.Join(c.CodexRoot, "archived_sessions", filepath.Base(src))
		},
		"zst": func(src string, c source.Config) string { return src + ".zst" },
	} {
		t.Run(name, func(t *testing.T) {
			c, db := setup(t)
			src := codexSession(t, c, db)
			remove(t, src)
			write(t, alt(src, c), "LIVE")
			if _, err := Restore(db, c, "codex:"+codexID); !errors.Is(err, ErrSourcePresent) {
				t.Fatalf("err = %v, want ErrSourcePresent", err)
			}
			if _, err := os.Lstat(src); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("copy created at original path: %v", err)
			}
			s, _ := db.Session("codex:" + codexID)
			if ok, err := Present(db, c, s); err != nil || !ok {
				t.Errorf("Present = %v, %v; want true", ok, err)
			}
		})
	}
}

// I2: children go first and their failures do not stop the rest; main is last.
func TestRestore_ChildFailureKeepsGoing(t *testing.T) {
	c, db := setup(t)
	main, a, b := claudeSession(t, c, db)
	remove(t, main, a, b, c.BackupPath(source.Claude, subA))

	r, err := Restore(db, c, "claude:"+uuid1)
	if err == nil {
		t.Fatal("want an error for the child whose backup is gone")
	}
	if len(r.Failed) != 1 || r.Failed[0] != a {
		t.Errorf("Failed = %v, want [%s]", r.Failed, a)
	}
	if !has(r.Restored, main) || !has(r.Restored, b) {
		t.Errorf("Restored = %v, want main and b", r.Restored)
	}
	noTemp(t, c.ClaudeRoot)
}

// I2: if main fails, the children are already back and a rerun can retry main.
func TestRestore_MainFailureIsRetryable(t *testing.T) {
	c, db := setup(t)
	main, a, b := claudeSession(t, c, db)
	bp := c.BackupPath(source.Claude, mainRel)
	saved := read(t, bp)
	remove(t, main, a, b, bp)
	if _, err := db.Exec(`UPDATE sessions SET source_present=0 WHERE session_key=?`, "claude:"+uuid1); err != nil {
		t.Fatal(err)
	}

	r, err := Restore(db, c, "claude:"+uuid1)
	if err == nil || len(r.Failed) != 1 || r.Failed[0] != main {
		t.Fatalf("err = %v, Failed = %v; want main failed", err, r.Failed)
	}
	if !has(r.Restored, a) || !has(r.Restored, b) {
		t.Errorf("Restored = %v, want both children", r.Restored)
	}
	if s, err := db.Session("claude:" + uuid1); err != nil || s.SourcePresent {
		t.Errorf("main failed but session marked present: %+v, %v", s, err)
	}
	write(t, bp, saved)
	r, err = Restore(db, c, "claude:"+uuid1)
	if err != nil || len(r.Restored) != 1 || r.Restored[0] != main || len(r.Skipped) != 2 {
		t.Fatalf("rerun: err = %v, Restored = %v, Skipped = %v", err, r.Restored, r.Skipped)
	}
}

// I3: a source_path outside the harness root is never written.
func TestRestore_RefusesOutsideRoot(t *testing.T) {
	for name, path := range map[string]func(c source.Config) string{
		"absolute": func(c source.Config) string { return filepath.Join(filepath.Dir(c.DataDir), "outside", "x.jsonl") },
		"dotdot":   func(c source.Config) string { return c.ClaudeRoot + "/../../escape.jsonl" },
	} {
		t.Run(name, func(t *testing.T) {
			c, db := setup(t)
			main, a, b := claudeSession(t, c, db)
			remove(t, main, a, b)
			bad := path(c)
			if _, err := db.Exec(`UPDATE files SET source_path=? WHERE backup_path=?`, bad, "claude/"+subA); err != nil {
				t.Fatal(err)
			}
			r, err := Restore(db, c, "claude:"+uuid1)
			if err == nil || !has(r.Failed, bad) {
				t.Fatalf("err = %v, Failed = %v; want %s failed", err, r.Failed, bad)
			}
			if _, err := os.Lstat(filepath.Clean(bad)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("file written outside root: %v", err)
			}
			if _, err := os.Lstat(filepath.Dir(filepath.Clean(bad))); name == "absolute" && !errors.Is(err, os.ErrNotExist) {
				t.Errorf("directory created outside root: %v", err)
			}
		})
	}
}

// M2: a symlinked project folder pointing outside the root is not followed.
func TestRestore_RefusesSymlinkedProjectDir(t *testing.T) {
	c, db := setup(t)
	claudeSession(t, c, db)
	pdir := filepath.Join(c.ClaudeRoot, proj)
	if err := os.RemoveAll(pdir); err != nil {
		t.Fatal(err)
	}
	outside := t.TempDir()
	if err := os.Symlink(outside, pdir); err != nil {
		t.Fatal(err)
	}
	r, err := Restore(db, c, "claude:"+uuid1)
	if err == nil || len(r.Restored) != 0 {
		t.Fatalf("err = %v, Restored = %v; want refusal", err, r.Restored)
	}
	if ents, _ := os.ReadDir(outside); len(ents) != 0 {
		t.Errorf("written through symlink: %v", ents)
	}
}

// #42: a dangling symlinked project folder is refused by insideRoot, not by MkdirAll happening to fail.
func TestRestore_RefusesDanglingSymlinkedProjectDir(t *testing.T) {
	c, db := setup(t)
	claudeSession(t, c, db)
	pdir := filepath.Join(c.ClaudeRoot, proj)
	if err := os.RemoveAll(pdir); err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(t.TempDir(), "gone")
	if err := os.Symlink(gone, pdir); err != nil {
		t.Fatal(err)
	}
	r, err := Restore(db, c, "claude:"+uuid1)
	if err == nil || len(r.Restored) != 0 || len(r.Failed) != 3 || !strings.Contains(err.Error(), "dangling symlink") {
		t.Fatalf("err = %v, r = %+v; want all three refused as a dangling symlink", err, r)
	}
	if _, err := os.Lstat(gone); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("symlink target created: %v", err)
	}
}

// I3: a harness root that is itself a symlink is a normal setup.
func TestRestore_SymlinkedRootAllowed(t *testing.T) {
	c, db := setup(t)
	real := filepath.Join(t.TempDir(), "real projects")
	if err := os.MkdirAll(real, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(c.ClaudeRoot), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, c.ClaudeRoot); err != nil {
		t.Fatal(err)
	}
	main, a, b := claudeSession(t, c, db)
	if err := os.RemoveAll(filepath.Join(real, proj)); err != nil {
		t.Fatal(err)
	}
	r, err := Restore(db, c, "claude:"+uuid1)
	if err != nil || len(r.Restored) != 3 {
		t.Fatalf("err = %v, Restored = %v", err, r.Restored)
	}
	for _, p := range []string{main, a, b} {
		if _, err := os.Stat(p); err != nil {
			t.Error(err)
		}
	}
}

// I4: after a restore the index and Present agree that the source is back.
func TestRestore_MarksSourcePresent(t *testing.T) {
	c, db := setup(t)
	main, a, b := claudeSession(t, c, db)
	remove(t, main, a, b)
	update(t, c, db)
	s, _ := db.Session("claude:" + uuid1)
	if s.SourcePresent {
		t.Fatal("fixture: index should see the source missing")
	}
	if ok, err := Present(db, c, s); err != nil || ok {
		t.Fatalf("Present before restore = %v, %v", ok, err)
	}
	if _, err := Restore(db, c, "claude:"+uuid1); err != nil {
		t.Fatal(err)
	}
	s, _ = db.Session("claude:" + uuid1)
	if !s.SourcePresent || s.MissingSince != "" {
		t.Errorf("after restore: SourcePresent = %v, MissingSince = %q", s.SourcePresent, s.MissingSince)
	}
	if ok, err := Present(db, c, s); err != nil || !ok {
		t.Errorf("Present after restore = %v, %v", ok, err)
	}
}

// A subagent cannot be resumed on its own, so restoring one restores its parent session (#53).
func TestRestore_SubagentKeyRestoresParent(t *testing.T) {
	c, db := setup(t)
	main, a, b := claudeSession(t, c, db)
	remove(t, main, a, b)
	kids, err := db.Children("claude:" + uuid1)
	if err != nil || len(kids) != 2 {
		t.Fatalf("children = %v, %v", kids, err)
	}
	r, err := Restore(db, c, kids[0].Key)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{main, a, b} {
		if !has(r.Restored, p) {
			t.Errorf("%s not in Restored %v", p, r.Restored)
		}
	}
	if !strings.Contains(r.ResumeLine, "claude --resume "+uuid1) {
		t.Errorf("ResumeLine = %q, want the parent's", r.ResumeLine)
	}

	// Parent main present, one subagent missing: only that file is written, and a rerun has nothing to do.
	remove(t, a)
	r, err = Restore(db, c, kids[0].Key)
	if err != nil || len(r.Restored) != 1 || r.Restored[0] != a || !has(r.Skipped, main) || !has(r.Skipped, b) {
		t.Errorf("fill one subagent: %+v, %v", r, err)
	}
	if r, err := Restore(db, c, kids[0].Key); !errors.Is(err, ErrSourcePresent) || len(r.Restored) != 0 {
		t.Errorf("rerun: %+v, %v", r, err)
	}

	// Parent not indexed: nothing to resume, so nothing is written.
	remove(t, main, a, b)
	if _, err := db.Exec(`DELETE FROM sessions WHERE session_key = ?`, "claude:"+uuid1); err != nil {
		t.Fatal(err)
	}
	r, err = Restore(db, c, kids[0].Key)
	if err == nil || !strings.Contains(err.Error(), "is not indexed") || len(r.Restored) != 0 {
		t.Errorf("orphan subagent: %+v, %v", r, err)
	}
	for _, p := range []string{main, a, b} {
		if _, err := os.Lstat(p); err == nil {
			t.Errorf("%s written for an orphan subagent", p)
		}
	}
}
