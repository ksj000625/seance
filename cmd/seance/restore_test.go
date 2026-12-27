package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ksj000625/seance/internal/index"
	"github.com/ksj000625/seance/internal/source"
)

const (
	cliUUID = "11111111-1111-4111-8111-111111111111"
	cliProj = "-Users-me-app"
)

// capture runs fn with stdout and stderr redirected and returns its exit code and both outputs.
func capture(t *testing.T, fn func() int) (code int, stdout, stderr string) {
	t.Helper()
	read := func(f *os.File, out *string, done chan struct{}) {
		b, _ := io.ReadAll(f)
		*out = string(b)
		close(done)
	}
	oldOut, oldErr := os.Stdout, os.Stderr
	or, ow, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	er, ew, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	outDone, errDone := make(chan struct{}), make(chan struct{})
	go read(or, &stdout, outDone)
	go read(er, &stderr, errDone)
	os.Stdout, os.Stderr = ow, ew
	defer func() { os.Stdout, os.Stderr = oldOut, oldErr }()
	code = fn()
	ow.Close()
	ew.Close()
	<-outDone
	<-errDone
	return code, stdout, stderr
}

// cliSession writes a Claude session with one subagent, syncs it, and returns the config, the source
// paths, and the subagent's native id (what the CLI takes).
func cliSession(t *testing.T) (c source.Config, main, sub, subID string) {
	t.Helper()
	c = homeConfig(t)
	line := `{"type":"user","sessionId":"` + cliUUID + `","cwd":"/Users/me/app","timestamp":"2026-01-02T01:00:00Z","message":{"role":"user","content":"hi"}}` + "\n"
	main = filepath.Join(c.ClaudeRoot, cliProj, cliUUID+".jsonl")
	sub = filepath.Join(c.ClaudeRoot, cliProj, cliUUID, "subagents", "agent-a1b2c3d4.jsonl")
	for _, p := range []string{main, sub} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(line), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if code, _, stderr := capture(t, func() int { return runSync(nil) }); code != 0 {
		t.Fatalf("sync = %d: %s", code, stderr)
	}
	db, err := index.Open(filepath.Join(c.DataDir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	kids, err := db.Children("claude:" + cliUUID)
	if err != nil || len(kids) != 1 {
		t.Fatalf("children = %v, %v", kids, err)
	}
	return c, main, sub, kids[0].NativeID
}

func TestRunRestoreAndResume_Branches(t *testing.T) {
	c, main, sub, subID := cliSession(t)
	key := cliUUID

	// Parent present: a subagent points at its parent's resume line.
	code, stdout, stderr := capture(t, func() int { return runResume([]string{subID}) })
	if code != 1 || !strings.Contains(stderr, "resume its parent session instead") || !strings.Contains(stdout, "claude --resume "+cliUUID) {
		t.Errorf("subagent, parent present: %d %q %q", code, stdout, stderr)
	}
	code, _, stderr = capture(t, func() int { return runRestore([]string{key}) })
	if code != 1 || !strings.Contains(stderr, "still exists, resume it instead") {
		t.Errorf("restore present: %d %q", code, stderr)
	}

	for _, p := range []string{main, sub} {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	code, _, stderr = capture(t, func() int { return runResume([]string{subID}) })
	if code != 1 || !strings.Contains(stderr, "seance restore "+key+"` first") {
		t.Errorf("subagent, parent gone: %d %q", code, stderr)
	}
	code, _, stderr = capture(t, func() int { return runResume([]string{key}) })
	if code != 1 || !strings.Contains(stderr, "run `seance restore "+key+"` first") {
		t.Errorf("resume gone: %d %q", code, stderr)
	}

	// The subagent's backup is unreadable: main comes back, the rerun hint shows, and a rerun fills the gap.
	bp := c.BackupPath(source.Claude, cliProj+"/"+cliUUID+"/subagents/agent-a1b2c3d4.jsonl")
	saved, err := os.ReadFile(bp)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(bp); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr = capture(t, func() int { return runRestore([]string{key}) })
	if code != 1 || !strings.Contains(stdout, "restored "+main) || !strings.Contains(stdout, "FAILED "+sub) ||
		!strings.Contains(stderr, "fix the cause and rerun") {
		t.Errorf("restore with a failed child: %d %q %q", code, stdout, stderr)
	}
	if err := os.WriteFile(bp, saved, 0o600); err != nil {
		t.Fatal(err)
	}
	code, stdout, stderr = capture(t, func() int { return runRestore([]string{key}) })
	if code != 0 || !strings.Contains(stdout, "restored "+sub) || !strings.Contains(stdout, "skipped (already exists) "+main) ||
		!strings.Contains(stdout, "resume with:") {
		t.Errorf("rerun: %d %q %q", code, stdout, stderr)
	}
	if b, err := os.ReadFile(sub); err != nil || string(b) != string(saved) {
		t.Errorf("subagent after rerun: %q, %v", b, err)
	}
}

func TestRunRestore_SubagentRestoresParent(t *testing.T) {
	_, main, sub, subID := cliSession(t)
	for _, p := range []string{main, sub} {
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
	}
	code, stdout, stderr := capture(t, func() int { return runRestore([]string{subID}) })
	if code != 0 || !strings.Contains(stdout, "restored "+main) || !strings.Contains(stdout, "restored "+sub) ||
		!strings.Contains(stdout, "claude --resume "+cliUUID) || !strings.Contains(stderr, "restoring its parent session") {
		t.Errorf("restore subagent: %d %q %q", code, stdout, stderr)
	}
}
