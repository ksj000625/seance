package source

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func tempConfig(t *testing.T) Config {
	t.Helper()
	base := t.TempDir()
	c := Config{
		ClaudeRoot: filepath.Join(base, "claude"),
		CodexRoot:  filepath.Join(base, "codex"),
		DataDir:    filepath.Join(base, "data"),
	}
	for _, d := range []string{c.ClaudeRoot, c.CodexRoot} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return c
}

func touch(t *testing.T, root, rel string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func symlink(t *testing.T, root, rel string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/Users/me/target.jsonl", p); err != nil {
		t.Fatal(err)
	}
}

func rels(t *testing.T, files []File, err error) []string {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, f := range files {
		out = append(out, string(f.Harness)+":"+f.Rel)
	}
	sort.Strings(out)
	return out
}

func TestEnumerate(t *testing.T) {
	c := tempConfig(t)
	touch(t, c.ClaudeRoot, "-Users-me-app/aaa.jsonl")
	touch(t, c.ClaudeRoot, "-Users-me-app/aaa/subagents/agent-1.jsonl")
	touch(t, c.ClaudeRoot, "-Users-me-app/notes.txt")
	touch(t, c.CodexRoot, "sessions/2026/11/12/rollout-2026-11-12T17-02-36-x.jsonl")
	touch(t, c.CodexRoot, "sessions/2026/05/04/rollout-2026-05-04T01-00-00-y.jsonl.zst")
	touch(t, c.CodexRoot, "archived_sessions/rollout-2026-10-01T00-00-00-z.jsonl")
	touch(t, c.CodexRoot, "history.jsonl")
	touch(t, c.CodexRoot, "archived_sessions/sub/rollout-2026-10-02T00-00-00-w.jsonl") // only direct children count
	symlink(t, c.ClaudeRoot, "-Users-me-app/link.jsonl")
	files, err := Enumerate(c)
	got := rels(t, files, err)
	want := []string{
		"claude:-Users-me-app/aaa.jsonl",
		"claude:-Users-me-app/aaa/subagents/agent-1.jsonl",
		"codex:archived_sessions/rollout-2026-10-01T00-00-00-z.jsonl",
		"codex:sessions/2026/05/04/rollout-2026-05-04T01-00-00-y.jsonl.zst",
		"codex:sessions/2026/11/12/rollout-2026-11-12T17-02-36-x.jsonl",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v\nwant %v", got, want)
	}
	for _, f := range files {
		root, err := filepath.EvalSymlinks(c.Root(f.Harness)) // Abs is based on the resolved root (/var -> /private/var on macOS)
		if err != nil {
			t.Fatal(err)
		}
		if f.Abs != filepath.Join(root, filepath.FromSlash(f.Rel)) {
			t.Errorf("Abs %q does not match Rel %q", f.Abs, f.Rel)
		}
	}
}

func TestEnumerate_MissingRoots(t *testing.T) {
	base := t.TempDir()
	c := Config{ClaudeRoot: filepath.Join(base, "nope"), CodexRoot: filepath.Join(base, "nope2"), DataDir: base}
	files, err := Enumerate(c)
	if err != nil || len(files) != 0 {
		t.Fatalf("got %v, %v; want no files and no error", files, err)
	}
}

func TestEnumerate_SymlinkedRoot(t *testing.T) {
	c := tempConfig(t)
	touch(t, c.ClaudeRoot, "p/aaa.jsonl")
	touch(t, c.CodexRoot, "sessions/2026/11/12/rollout-2026-11-12T17-02-36-x.jsonl")
	link := func(root string) string {
		l := root + "-link"
		if err := os.Symlink(root, l); err != nil {
			t.Fatal(err)
		}
		return l
	}
	c.ClaudeRoot, c.CodexRoot = link(c.ClaudeRoot), link(c.CodexRoot)
	files, err := Enumerate(c)
	got := rels(t, files, err)
	want := []string{
		"claude:p/aaa.jsonl",
		"codex:sessions/2026/11/12/rollout-2026-11-12T17-02-36-x.jsonl",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestEnumerate_UnreadableDirSkipped(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	c := tempConfig(t)
	touch(t, c.ClaudeRoot, "ok/aaa.jsonl")
	touch(t, c.ClaudeRoot, "locked/bbb.jsonl")
	touch(t, c.CodexRoot, "sessions/2026/11/12/rollout-2026-11-12T17-02-36-x.jsonl")
	locked := filepath.Join(c.ClaudeRoot, "locked")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o700) })
	files, err := Enumerate(c)
	if !errors.Is(err, fs.ErrPermission) || !strings.Contains(err.Error(), "locked") {
		t.Fatalf("err = %v, want a permission error naming the locked dir", err)
	}
	got := rels(t, files, nil)
	want := []string{"claude:ok/aaa.jsonl", "codex:sessions/2026/11/12/rollout-2026-11-12T17-02-36-x.jsonl"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestEnumerate_UnreadableRootSkipsOnlyThatHarness(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	c := tempConfig(t)
	touch(t, c.ClaudeRoot, "p/aaa.jsonl")
	touch(t, c.CodexRoot, "sessions/2026/11/12/rollout-2026-11-12T17-02-36-x.jsonl")
	if err := os.Chmod(c.CodexRoot, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(c.CodexRoot, 0o700) })
	files, err := Enumerate(c)
	if !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("err = %v, want a permission error", err)
	}
	if got := rels(t, files, nil); !reflect.DeepEqual(got, []string{"claude:p/aaa.jsonl"}) {
		t.Fatalf("got %v", got)
	}
}

func TestEnumerate_SkipsArtifacts(t *testing.T) {
	c := tempConfig(t)
	touch(t, c.ClaudeRoot, "p/aaa.jsonl")
	touch(t, c.ClaudeRoot, "p/aaa.jsonl.prev-20261117T000000-1")
	touch(t, c.ClaudeRoot, "p/aaa.prev-20261117T000000-1.jsonl")
	touch(t, c.ClaudeRoot, "p/bbb.tmp-123.jsonl")
	files, err := Enumerate(c)
	got := rels(t, files, err)
	want := []string{"claude:p/aaa.jsonl"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestDefaultConfig_Env(t *testing.T) {
	t.Setenv("CODEX_HOME", "/x")
	t.Setenv("CLAUDE_CONFIG_DIR", "/y")
	c, err := DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	if c.CodexRoot != "/x" || c.ClaudeRoot != "/y/projects" {
		t.Fatalf("got %+v", c)
	}
}

func TestDefaultConfig_Home(t *testing.T) {
	t.Setenv("CODEX_HOME", "")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("HOME", "/Users/me/") // trailing slash satisfies the check.sh path-leak grep
	c, err := DefaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	want := Config{
		ClaudeRoot: "/Users/me/.claude/projects",
		CodexRoot:  "/Users/me/.codex",
		DataDir:    "/Users/me/Library/Application Support/seance",
	}
	if c != want {
		t.Fatalf("got %+v, want %+v", c, want)
	}
}

func TestConfig_SaveLoad(t *testing.T) {
	c := tempConfig(t) // DataDir does not exist yet; Save must create it
	if err := c.Save(); err != nil {
		t.Fatal(err)
	}
	got, err := LoadConfig(c.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	if got != c {
		t.Fatalf("got %+v, want %+v", got, c)
	}
}

func TestLoadConfig_Missing(t *testing.T) {
	_, err := LoadConfig(t.TempDir())
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("got %v, want ErrNotExist", err)
	}
}

func TestConfig_BackupPath(t *testing.T) {
	c := Config{DataDir: "/d"}
	if got := c.BackupPath(Codex, "sessions/a.jsonl"); got != "/d/backups/codex/sessions/a.jsonl" {
		t.Fatal(got)
	}
}

func TestSave_DataDirPrivate(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "seance")
	if err := os.Mkdir(dir, 0o755); err != nil { // an install from before data dirs were private
		t.Fatal(err)
	}
	if err := (Config{DataDir: dir}).Save(); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o700 {
		t.Errorf("data dir mode %v, want 0700", fi.Mode().Perm())
	}
}
