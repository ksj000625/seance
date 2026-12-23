package source

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestOpenBackup_RawAndGz(t *testing.T) {
	dir := t.TempDir()
	want := []byte("{\"a\":1}\n{\"b\":2}\n")
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	zw.Write(want)
	zw.Close()
	files := map[string][]byte{
		"raw.jsonl":                         want,
		"x.jsonl.gz":                        gz.Bytes(),
		"x.jsonl.gz.prev-20260101T000000-1": gz.Bytes(),
		"one.jsonl":                         []byte("{"), // shorter than the magic
		"empty.jsonl":                       nil,
	}
	for name, b := range files {
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for name, b := range files {
		if name != "one.jsonl" && name != "empty.jsonl" {
			b = want
		}
		r, err := OpenBackup(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got, err := io.ReadAll(r)
		r.Close()
		if err != nil || !bytes.Equal(got, b) {
			t.Errorf("%s: got %q, %v", name, got, err)
		}
	}
	if _, err := OpenBackup(filepath.Join(dir, "missing")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("missing file: got %v, want ErrNotExist", err)
	}
	// The index may still name the raw file after compaction replaced it with x.jsonl.gz.
	r, err := OpenBackup(filepath.Join(dir, "x.jsonl"))
	if err != nil {
		t.Fatalf("compacted raw name: %v", err)
	}
	got, err := io.ReadAll(r)
	r.Close()
	if err != nil || !bytes.Equal(got, want) {
		t.Errorf("compacted raw name: got %q, %v", got, err)
	}
}

func TestSourceRel(t *testing.T) {
	for in, want := range map[string]string{
		"-Users-me-app/u.jsonl":                      "-Users-me-app/u.jsonl",
		"-Users-me-app/u.jsonl.gz":                   "-Users-me-app/u.jsonl",
		"-Users-me-app/u/subagents/agent-1.jsonl.gz": "-Users-me-app/u/subagents/agent-1.jsonl",
		"sessions/2026/01/02/rollout-x.jsonl.zst":    "sessions/2026/01/02/rollout-x.jsonl.zst",
	} {
		if got := SourceRel(in); got != want {
			t.Errorf("SourceRel(%q) = %q, want %q", in, got, want)
		}
	}
}
