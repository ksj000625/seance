package parse

import (
	"encoding/json"
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var corpusDir = flag.String("corpus", "", "directory of real Claude sessions to regress against (read only)")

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
