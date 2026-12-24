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
	"time"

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

func TestRun_UnreadableSourceDirContinues(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	c := runFixture(t)
	locked := filepath.Join(c.ClaudeRoot, "-Users-me-locked")
	write2(t, filepath.Join(locked, "b.jsonl"), "{}\n")
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o700) })
	var log bytes.Buffer
	r, err := Run(c, &log)
	if err != nil {
		t.Fatal(err)
	}
	if r.Errors != 1 || r.Copied != 2 || !strings.Contains(log.String(), "-Users-me-locked") {
		t.Fatalf("r=%+v log=%q", r, log.String())
	}
}

func TestRun_UnreadableRootBacksUpOtherHarness(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	c := runFixture(t)
	if err := os.Chmod(c.CodexRoot, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(c.CodexRoot, 0o700) })
	var log bytes.Buffer
	r, err := Run(c, &log)
	if err != nil {
		t.Fatal(err)
	}
	if r.Errors != 1 || r.Copied != 1 || !exists(c.BackupPath(source.Claude, "-Users-me-app/a.jsonl")) {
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

func TestRun_GenerationWarningSymlinkedBackupRoot(t *testing.T) {
	c := runFixture(t)
	src := filepath.Join(c.ClaudeRoot, "-Users-me-app", "a.jsonl")
	for i := 12; i >= 2; i-- { // each run shrinks the source, so each run adds a generation
		write(t, src, bytes.Repeat([]byte("x"), 100+i))
		run(t, c)
	}
	link := filepath.Join(c.DataDir, "backups", "claude")
	real := filepath.Join(t.TempDir(), "claude-backups")
	if err := os.Rename(link, real); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	write(t, src, bytes.Repeat([]byte("x"), 101))
	last := run(t, c)
	want := c.BackupPath(source.Claude, "-Users-me-app/a.jsonl") // the configured path, not the link target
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

// compactLater makes the compaction pass see every backup as 8 days idle.
func compactLater(t *testing.T) {
	t.Helper()
	old := compactNow
	compactNow = func() time.Time { return time.Now().Add(8 * 24 * time.Hour) }
	t.Cleanup(func() { compactNow = old })
}

func run(t *testing.T, c source.Config) Report {
	t.Helper()
	r, err := Run(c, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// fixtureBackups returns the raw backup path and source bytes of runFixture's two sessions, Claude first.
func fixtureBackups(c source.Config) (dsts []string, srcs []string) {
	return []string{
		c.BackupPath(source.Claude, "-Users-me-app/a.jsonl"),
		c.BackupPath(source.Codex, "sessions/2026/11/12/rollout-x.jsonl"),
	}, []string{
		"{\"claude\":1}\n",
		"{\"codex\":1}\n",
	}
}

func TestRun_CompactsIdleBackups(t *testing.T) {
	c := runFixture(t)
	if r := run(t, c); r.Copied != 2 || r.Compacted != 0 {
		t.Fatalf("first run = %+v", r)
	}
	compactLater(t)
	if r := run(t, c); r.Compacted != 2 || r.Errors != 0 {
		t.Fatalf("compact run = %+v", r)
	}
	dsts, srcs := fixtureBackups(c)
	for i, dst := range dsts {
		if exists(dst) {
			t.Errorf("%s still exists", dst)
		}
		if got := string(gunzip(t, dst+".gz")); got != srcs[i] {
			t.Errorf("%s.gz = %q, want %q", dst, got, srcs[i])
		}
	}
	if r := run(t, c); r.Compacted != 0 || r.Copied != 0 || r.Errors != 0 {
		t.Fatalf("third run = %+v", r)
	}
	for _, dst := range dsts {
		if exists(dst) {
			t.Errorf("%s reappeared", dst)
		}
	}
}

func TestRun_CompactsDeletedSource(t *testing.T) {
	c := runFixture(t)
	run(t, c)
	if err := os.Remove(filepath.Join(c.ClaudeRoot, "-Users-me-app", "a.jsonl")); err != nil {
		t.Fatal(err)
	}
	compactLater(t)
	if r := run(t, c); r.Compacted != 2 || r.Errors != 0 {
		t.Fatalf("r = %+v", r)
	}
	dsts, srcs := fixtureBackups(c)
	if exists(dsts[0]) || string(gunzip(t, dsts[0]+".gz")) != srcs[0] {
		t.Errorf("deleted source's backup not compacted to its bytes")
	}
}

func TestRun_FinishesInterruptedCompactionDeletedSource(t *testing.T) {
	c := runFixture(t)
	run(t, c)
	if err := os.Remove(filepath.Join(c.ClaudeRoot, "-Users-me-app", "a.jsonl")); err != nil {
		t.Fatal(err)
	}
	compactLater(t)
	beforeRawRemove = func() error { return errors.New("interrupted") }
	t.Cleanup(func() { beforeRawRemove = func() error { return nil } })
	if r := run(t, c); r.Errors != 2 {
		t.Fatalf("interrupted run = %+v", r)
	}
	dsts, srcs := fixtureBackups(c)
	if !exists(dsts[0]) || !exists(dsts[0]+".gz") {
		t.Fatal("want both raw and .gz after the interrupted compaction")
	}

	beforeRawRemove = func() error { return nil }
	// The live codex source is finished by SyncFile, which does not count it; the pass finishes claude.
	if r := run(t, c); r.Compacted != 1 || r.Errors != 0 {
		t.Fatalf("finishing run = %+v", r)
	}
	for i, dst := range dsts {
		if exists(dst) {
			t.Errorf("%s still exists", dst)
		}
		if got := string(gunzip(t, dst+".gz")); got != srcs[i] {
			t.Errorf("%s.gz = %q, want %q", dst, got, srcs[i])
		}
	}
	globN(t, dsts[0]+".gz.prev-*", 0)
}

func TestRun_KeepsRawWhenGzBodyDiffersDeletedSource(t *testing.T) {
	c := runFixture(t)
	run(t, c)
	if err := os.Remove(filepath.Join(c.ClaudeRoot, "-Users-me-app", "a.jsonl")); err != nil {
		t.Fatal(err)
	}
	dsts, srcs := fixtureBackups(c)
	writeHeaderMatchGz(t, dsts[0], []byte("other\n"))
	gzBefore := read(t, dsts[0]+".gz")
	compactLater(t)
	if r := run(t, c); r.Compacted != 1 || r.Errors != 0 {
		t.Fatalf("r = %+v", r)
	}
	assertEqual(t, dsts[0], []byte(srcs[0]))
	assertEqual(t, dsts[0]+".gz", gzBefore)
}

func TestRun_CompactBudget(t *testing.T) {
	old := compactBudget
	compactBudget = 1
	t.Cleanup(func() { compactBudget = old })
	c := runFixture(t)
	run(t, c)
	compactLater(t)
	dsts, _ := fixtureBackups(c)
	// The first file of a run is allowed past the budget; the pass then stops before the second.
	for i, want := range [][2]bool{{true, false}, {true, true}, {true, true}} {
		if r := run(t, c); r.Errors != 0 || r.Compacted != map[int]int{0: 1, 1: 1, 2: 0}[i] {
			t.Fatalf("run %d = %+v", i, r)
		}
		for j, dst := range dsts {
			if got := exists(dst + ".gz"); got != want[j] || exists(dst) == want[j] {
				t.Errorf("run %d: %s compacted = %v, want %v", i, dst, got, want[j])
			}
		}
	}
}

// #43: a failed attempt may read the whole file, so it uses the budget too.
func TestRun_CompactBudgetCountsFailedAttempts(t *testing.T) {
	old := compactBudget
	compactBudget = 1
	t.Cleanup(func() { compactBudget = old })
	afterGzFill = func(tmp string) { appendTo(t, tmp, []byte("x")) } // every check fails
	t.Cleanup(func() { afterGzFill = func(string) {} })
	c := runFixture(t)
	run(t, c)
	compactLater(t)
	if r := run(t, c); r.Errors != 1 || r.Compacted != 0 {
		t.Fatalf("r = %+v, want one failed attempt and then a stop for the budget", r)
	}
}

// #43: a file that cannot be opened reads nothing, so it does not use the budget and starve the rest.
func TestRun_CompactPermissionErrorKeepsBudget(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores file permissions")
	}
	old := compactBudget
	compactBudget = 1
	t.Cleanup(func() { compactBudget = old })
	c := runFixture(t)
	run(t, c)
	dsts, srcs := fixtureBackups(c)
	if err := os.Chmod(dsts[0], 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dsts[0], 0o600) })
	compactLater(t)
	if r := run(t, c); r.Errors != 1 || r.Compacted != 1 {
		t.Fatalf("r = %+v, want the claude failure and the codex compaction", r)
	}
	if exists(dsts[1]) || string(gunzip(t, dsts[1]+".gz")) != srcs[1] {
		t.Error("codex backup not compacted")
	}
}

// #43: walk errors in the compaction pass count as errors, and a dangling backups/<harness> is reported.
func TestRun_CompactWalkErrorsCounted(t *testing.T) {
	t.Run("unreadable directory", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root ignores directory permissions")
		}
		c := runFixture(t)
		run(t, c)
		locked := c.BackupPath(source.Claude, "locked")
		if err := os.Mkdir(locked, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { os.Chmod(locked, 0o700) })
		var log bytes.Buffer
		r, err := Run(c, &log)
		if err != nil || r.Errors != 1 || !strings.Contains(log.String(), "error: compact scan "+locked) {
			t.Fatalf("r = %+v err = %v log = %q", r, err, log.String())
		}
	})
	t.Run("dangling harness directory", func(t *testing.T) {
		c := runFixture(t)
		if err := os.RemoveAll(c.CodexRoot); err != nil { // no codex sources, so only the pass sees the link
			t.Fatal(err)
		}
		top := c.BackupPath(source.Codex, "")
		if err := os.MkdirAll(filepath.Dir(top), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join(t.TempDir(), "unmounted"), top); err != nil {
			t.Fatal(err)
		}
		var log bytes.Buffer
		r, err := Run(c, &log)
		if err != nil || r.Errors != 1 || !strings.Contains(log.String(), "error: compact scan "+top+": "+top+" is a dangling symlink") {
			t.Fatalf("r = %+v err = %v log = %q", r, err, log.String())
		}
	})
}

// #43: a compactable error (here dst.gz's name is too long to stat) is logged and counted.
func TestRun_CompactableErrorCounted(t *testing.T) {
	c := runFixture(t)
	dst := c.BackupPath(source.Claude, "-Users-me-app/"+strings.Repeat("a", 248)+".jsonl") // dst.gz exceeds NAME_MAX
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, dst, []byte("x\n"))
	makeCold(t, dst)
	compactLater(t)
	var log bytes.Buffer
	r, err := Run(c, &log)
	if err != nil || r.Errors != 1 || !strings.Contains(log.String(), "error: compact "+dst+": ") {
		t.Fatalf("r = %+v err = %v log = %q", r, err, log.String())
	}
	if string(read(t, dst)) != "x\n" {
		t.Error("raw backup changed")
	}
}

func TestRun_CompactLowDiskSkips(t *testing.T) {
	c := runFixture(t)
	run(t, c)
	compactLater(t)
	old := minFreeBytes
	minFreeBytes = 1 << 62
	t.Cleanup(func() { minFreeBytes = old })
	// The pass stops at the first low-disk skip, so the second candidate is not counted.
	if r := run(t, c); r.Compacted != 0 || r.Skipped != 1 || r.Errors != 0 {
		t.Fatalf("r = %+v", r)
	}
	dsts, srcs := fixtureBackups(c)
	for i, dst := range dsts {
		if got := string(read(t, dst)); got != srcs[i] || exists(dst+".gz") {
			t.Errorf("%s = %q, gz exists %v", dst, got, exists(dst+".gz"))
		}
	}
}

func TestRun_CompactErrorContinues(t *testing.T) {
	c := runFixture(t)
	run(t, c)
	dsts, srcs := fixtureBackups(c)
	dir := filepath.Dir(dsts[0])
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) }) // so TempDir cleanup works
	compactLater(t)
	var log bytes.Buffer
	r, err := Run(c, &log)
	if err != nil {
		t.Fatal(err)
	}
	if r.Errors != 1 || r.Compacted != 1 || !strings.Contains(log.String(), "error: compact "+dsts[0]) {
		t.Fatalf("r = %+v log = %q", r, log.String())
	}
	if got := string(read(t, dsts[0])); got != srcs[0] || exists(dsts[0]+".gz") {
		t.Errorf("claude raw backup = %q, gz exists %v", got, exists(dsts[0]+".gz"))
	}
	if exists(dsts[1]) || string(gunzip(t, dsts[1]+".gz")) != srcs[1] {
		t.Errorf("codex backup not compacted")
	}
}

func TestRun_CompactsSymlinkedBackupRoot(t *testing.T) {
	c := runFixture(t)
	run(t, c)
	link := filepath.Join(c.DataDir, "backups", "claude")
	real := filepath.Join(t.TempDir(), "claude-backups")
	if err := os.Rename(link, real); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	compactLater(t)
	if r := run(t, c); r.Compacted != 2 || r.Errors != 0 {
		t.Fatalf("r = %+v", r)
	}
	if !exists(filepath.Join(real, "-Users-me-app", "a.jsonl.gz")) {
		t.Error("claude backup behind the symlink not compacted")
	}
}
