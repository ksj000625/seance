package parse

import (
	"encoding/json"
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var corpusDir = flag.String("corpus", "", "directory of real Claude sessions to regress against (read only)")

var codexDir = flag.String("codex", "", "Codex root (e.g. ~/.codex) to regress against (read only)")

func TestCorpusClaude(t *testing.T) {
	if *corpusDir == "" {
		t.Skip("no -corpus flag")
	}
	var files, bad, fallback int
	prefixes := map[string]int{}
	err := filepath.WalkDir(*corpusDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".jsonl") {
			return err
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		s, err := Claude(f)
		if err != nil {
			t.Errorf("parse error in a file: %v", err)
			return nil
		}
		files++
		bad += s.BadLines
		if s.Title == FallbackTitle(s.StartedAt) {
			fallback++
			// Only the start of the first user line, to choose exclusion prefixes.
			if _, err := f.Seek(0, 0); err == nil {
				prefixes[firstUserPrefix(f)]++
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("files=%d badLines=%d fallback=%d (%.1f%%)", files, bad, fallback, 100*float64(fallback)/float64(max(files, 1)))
	if bad != 0 {
		t.Errorf("badLines = %d, want 0", bad)
	}
	for p, n := range prefixes {
		t.Logf("fallback prefix %q: %d", p, n)
	}
}

// firstUserPrefix returns up to 30 runes of the first non-empty user text (isMeta included).
// It logs session text: for local manual runs only, never in CI.
func firstUserPrefix(r *os.File) string {
	prefix := "(none)"
	_, _ = eachLine(r, func(line []byte) bool {
		if prefix != "(none)" {
			return true
		}
		var l claudeLine
		if json.Unmarshal(line, &l) == nil && l.Type == "user" {
			if t := strings.TrimSpace(claudeText(l.Message.Content)); t != "" {
				first, _, _ := strings.Cut(t, "\n")
				r := []rune(first)
				prefix = string(r[:min(30, len(r))])
			}
		}
		return true
	})
	return prefix
}

var leadingTag = regexp.MustCompile(`^<([A-Za-z0-9_ \-]{1,40})[ >]`)

func TestCorpusCodex(t *testing.T) {
	if *codexDir == "" {
		t.Skip("no -codex flag")
	}
	var paths []string
	for _, pat := range []string{"sessions/*/*/*/rollout-*.jsonl", "sessions/*/rollout-*.jsonl", "archived_sessions/rollout-*.jsonl"} {
		m, _ := filepath.Glob(filepath.Join(*codexDir, pat))
		paths = append(paths, m...)
	}
	var files, bad, fallback int
	tags := map[string]int{}
	for _, p := range paths {
		f, err := os.Open(p)
		if err != nil {
			t.Errorf("open: %v", err)
			continue
		}
		s, err := Codex(f)
		f.Close()
		if err != nil {
			t.Errorf("parse error in a file: %v", err)
			continue
		}
		files++
		bad += s.BadLines
		if s.Title == FallbackTitle(s.StartedAt) {
			fallback++
		}
		for _, m := range s.Messages {
			if m.Role == "user" {
				// Tag names only, never session text.
				if g := leadingTag.FindStringSubmatch(strings.TrimSpace(m.Text)); g != nil {
					tags[g[1]]++
				}
				break
			}
		}
	}
	t.Logf("files=%d badLines=%d fallback=%d (%.1f%%)", files, bad, fallback, 100*float64(fallback)/float64(max(files, 1)))
	if bad != 0 {
		t.Errorf("badLines = %d, want 0", bad)
	}
	for tag, n := range tags {
		t.Logf("leading tag %q: %d", tag, n)
	}
	threads, err := CodexThreads(*codexDir)
	if err != nil {
		t.Error(err)
	}
	items, err := CodexHistoryItems(*codexDir)
	if err != nil {
		t.Error(err)
	}
	t.Logf("threads rows=%d, thread_items threads=%d", len(threads), len(items))
}
