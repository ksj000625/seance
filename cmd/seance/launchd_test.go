package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ksj000625/seance/internal/source"
)

func TestPlist(t *testing.T) {
	p := plist("/usr/local/bin/seance", "/Users/me/Library/Application Support/seance")
	for _, want := range []string{
		"<string>local.seance.sync</string>",
		"<string>/usr/local/bin/seance</string>",
		"<string>sync</string>",
		"<key>StartInterval</key>\n\t<integer>300</integer>",
		"<key>RunAtLoad</key>\n\t<true/>",
		"<key>ProcessType</key>\n\t<string>Background</string>",
		"<key>StandardOutPath</key>\n\t<string>/Users/me/Library/Application Support/seance/logs/sync.log</string>",
		"<key>StandardErrorPath</key>\n\t<string>/Users/me/Library/Application Support/seance/logs/sync.log</string>",
	} {
		if !strings.Contains(p, want) {
			t.Errorf("plist missing %q\n%s", want, p)
		}
	}
}

func TestPlistEscapesXML(t *testing.T) {
	p := plist("/a&b/seance", "/d<e>")
	if !strings.Contains(p, "<string>/a&amp;b/seance</string>") {
		t.Errorf("exe not escaped:\n%s", p)
	}
	if !strings.Contains(p, "/d&lt;e&gt;/logs/sync.log") {
		t.Errorf("dataDir not escaped:\n%s", p)
	}
}

func TestWriteFileAtomic(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.plist")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(path, []byte("new")); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != "new" {
		t.Errorf("content = %q", b)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o644 {
		t.Errorf("mode = %v", fi.Mode().Perm())
	}
	if es, _ := os.ReadDir(dir); len(es) != 1 {
		t.Errorf("leftover files: %v", es)
	}
}

func TestReportRoots(t *testing.T) {
	c := source.Config{ClaudeRoot: "/Users/me/.claude/projects", CodexRoot: "/Users/me/.codex"}
	var out bytes.Buffer
	reportRoots(&out, source.Config{}, false, c)
	want := "backing up Claude Code sessions from /Users/me/.claude/projects\nbacking up Codex sessions from /Users/me/.codex\n"
	if out.String() != want {
		t.Errorf("first install:\n%s", out.String())
	}
	out.Reset()
	reportRoots(&out, c, true, c)
	if out.String() != want {
		t.Errorf("same roots must not warn:\n%s", out.String())
	}
	out.Reset()
	reportRoots(&out, source.Config{ClaudeRoot: "/Users/me/.claude-work/projects", CodexRoot: "/Users/me/.codex"}, true, c)
	if !strings.Contains(out.String(), "note: these changed from /Users/me/.claude-work/projects and /Users/me/.codex") {
		t.Errorf("changed roots must warn:\n%s", out.String())
	}
}
