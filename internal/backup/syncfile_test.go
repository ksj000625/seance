package backup

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	// The host's free disk must never change results; tests that need the guard raise these.
	minFreeBytes = 0
	warnFreeBytes = 0
	os.Exit(m.Run())
}

// paths returns a source and a backup path in separate directories, so assertPreserved
// can scan the backup directory without matching the source.
func paths(t *testing.T, name string) (src, dst string) {
	t.Helper()
	root := t.TempDir()
	src = filepath.Join(root, "src", name)
	if err := os.MkdirAll(filepath.Dir(src), 0o700); err != nil {
		t.Fatal(err)
	}
	return src, filepath.Join(root, "bk", "proj", name)
}

func write(t *testing.T, path string, b []byte) {
	t.Helper()
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func appendTo(t *testing.T, path string, b []byte) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(b); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func gunzip(t *testing.T, path string) []byte {
	t.Helper()
	b, err := gunzipBytes(read(t, path))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func gunzipBytes(b []byte) ([]byte, error) {
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	return io.ReadAll(zr)
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func makeCold(t *testing.T, path string) {
	t.Helper()
	old := time.Now().Add(-8 * 24 * time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
}

func sync(t *testing.T, src, dst string, want Action) {
	t.Helper()
	got, err := SyncFile(src, dst)
	if err != nil {
		t.Fatalf("SyncFile: %v", err)
	}
	if got != want {
		t.Fatalf("action = %q, want %q", got, want)
	}
}

func assertEqual(t *testing.T, path string, want []byte) {
	t.Helper()
	if got := read(t, path); !bytes.Equal(got, want) {
		t.Fatalf("%s = %q, want %q", path, got, want)
	}
}

func globN(t *testing.T, pattern string, want int) []string {
	t.Helper()
	m, err := filepath.Glob(pattern)
	if err != nil {
		t.Fatal(err)
	}
	if len(m) != want {
		t.Fatalf("%s matched %v, want %d files", pattern, m, want)
	}
	return m
}

// assertPreserved checks that some backup file in dir (read through gzip when compressed)
// holds exactly the previous backup bytes.
func assertPreserved(t *testing.T, dir string, old []byte) {
	t.Helper()
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		if strings.Contains(e.Name(), ".tmp-") {
			continue
		}
		b := read(t, filepath.Join(dir, e.Name()))
		if bytes.HasPrefix(b, []byte{0x1f, 0x8b}) {
			if u, err := gunzipBytes(b); err == nil {
				b = u
			}
		}
		if bytes.Equal(b, old) {
			return
		}
	}
	t.Fatalf("no backup file in %s holds the previous bytes %q", dir, old)
}

func lines(n int) []byte {
	var b bytes.Buffer
	for i := 0; b.Len() < n; i++ {
		fmt.Fprintf(&b, "{\"n\":%d}\n", i)
	}
	return b.Bytes()
}

func TestSyncFile_NewFile(t *testing.T) {
	src, dst := paths(t, "a.jsonl")
	write(t, src, []byte("a\nb\n"))
	sync(t, src, dst, Copy)
	assertEqual(t, dst, []byte("a\nb\n"))
	globN(t, dst+".tmp-*", 0)
}

func TestSyncFile_Append(t *testing.T) {
	src, dst := paths(t, "a.jsonl")
	write(t, src, []byte("a\n"))
	sync(t, src, dst, Copy)
	appendTo(t, src, []byte("b\nc\n"))
	sync(t, src, dst, Append)
	assertEqual(t, dst, []byte("a\nb\nc\n"))
	globN(t, dst+".prev-*", 0) // the old bytes survive as dst's prefix, checked by the equality above
}

func TestSyncFile_NoChange(t *testing.T) {
	src, dst := paths(t, "a.jsonl")
	write(t, src, []byte("a\n"))
	sync(t, src, dst, Copy)
	sync(t, src, dst, None)
	assertEqual(t, dst, []byte("a\n"))
	assertPreserved(t, filepath.Dir(dst), []byte("a\n"))
}

func TestSyncFile_PartialLineThenRest(t *testing.T) {
	src, dst := paths(t, "a.jsonl")
	write(t, src, []byte("a\n{\"x\":"))
	sync(t, src, dst, Copy)
	appendTo(t, src, []byte("1}\n"))
	sync(t, src, dst, Append)
	assertEqual(t, dst, read(t, src))
}

func TestSyncFile_Shrunk(t *testing.T) {
	src, dst := paths(t, "a.jsonl")
	write(t, src, []byte("a\nb\nc\n"))
	sync(t, src, dst, Copy)
	write(t, src, []byte("z\n"))
	sync(t, src, dst, Generation)
	assertEqual(t, dst, []byte("z\n"))
	prev := globN(t, dst+".prev-*", 1)
	assertEqual(t, prev[0], []byte("a\nb\nc\n"))
	assertPreserved(t, filepath.Dir(dst), []byte("a\nb\nc\n"))
}

func TestSyncFile_HeadChanged(t *testing.T) {
	src, dst := paths(t, "a.jsonl")
	old := lines(10 << 10)
	write(t, src, old)
	sync(t, src, dst, Copy)
	changed := append([]byte{'X'}, old[1:]...)
	write(t, src, append(changed, "{\"new\":1}\n"...))
	sync(t, src, dst, Generation)
	assertEqual(t, dst, read(t, src))
	assertPreserved(t, filepath.Dir(dst), old)
}

func TestSyncFile_TailChanged(t *testing.T) {
	src, dst := paths(t, "a.jsonl")
	old := lines(10 << 10)
	write(t, src, old)
	sync(t, src, dst, Copy)
	changed := append(append([]byte{}, old[:len(old)-100]...), bytes.Repeat([]byte("y"), 100)...)
	write(t, src, append(changed, "{\"new\":1}\n"...))
	sync(t, src, dst, Generation)
	assertEqual(t, dst, read(t, src))
	assertPreserved(t, filepath.Dir(dst), old)
}

func TestSyncFile_ZstChanged(t *testing.T) {
	src, dst := paths(t, "rollout-1.jsonl.zst")
	old := bytes.Repeat([]byte{0x28, 0xb5, 0x2f, 0xfd}, 2048)
	write(t, src, old)
	sync(t, src, dst, Copy)
	sync(t, src, dst, None)
	changed := append([]byte{}, old...)
	changed[len(changed)-1] ^= 0xff
	write(t, src, changed)
	sync(t, src, dst, Generation)
	assertEqual(t, dst, changed)
	assertPreserved(t, filepath.Dir(dst), old)
}

func TestSyncFile_ZstGrown(t *testing.T) {
	// Same head and tail windows, larger size: a raw file would Append, a .zst must not.
	src, dst := paths(t, "rollout-1.jsonl.zst")
	old := bytes.Repeat([]byte{0x28, 0xb5, 0x2f, 0xfd}, 2048)
	write(t, src, old)
	sync(t, src, dst, Copy)
	appendTo(t, src, []byte{1, 2, 3})
	sync(t, src, dst, Generation)
	assertEqual(t, dst, read(t, src))
	prev := globN(t, dst+".prev-*", 1)
	assertEqual(t, prev[0], old)
}

func TestSyncFile_GenerationNameCollision(t *testing.T) {
	src, dst := paths(t, "a.jsonl")
	write(t, src, []byte("one\none\n"))
	sync(t, src, dst, Copy)
	// Start early in a second so both generations get the same timestamp.
	for time.Now().Nanosecond() > 500_000_000 {
		time.Sleep(10 * time.Millisecond)
	}
	write(t, src, []byte("two\n"))
	sync(t, src, dst, Generation)
	write(t, src, []byte("3\n"))
	sync(t, src, dst, Generation)
	prev := globN(t, dst+".prev-*", 2)
	if !strings.HasSuffix(prev[0], "-1") || !strings.HasSuffix(prev[1], "-2") ||
		strings.TrimSuffix(prev[0], "-1") != strings.TrimSuffix(prev[1], "-2") {
		t.Fatalf("prev names = %v, want the same timestamp with -1 and -2", prev)
	}
	assertEqual(t, prev[0], []byte("one\none\n"))
	assertEqual(t, prev[1], []byte("two\n"))
	assertEqual(t, dst, []byte("3\n"))
}

func TestSyncFile_SrcVanished(t *testing.T) {
	src, dst := paths(t, "a.jsonl")
	write(t, src, []byte("a\n"))
	sync(t, src, dst, Copy)
	if err := os.Remove(src); err != nil {
		t.Fatal(err)
	}
	if _, err := SyncFile(src, dst); err == nil {
		t.Fatal("SyncFile on a missing source returned nil error")
	}
	assertEqual(t, dst, []byte("a\n"))
	assertPreserved(t, filepath.Dir(dst), []byte("a\n"))
}

func TestSyncFile_ColdCompressed(t *testing.T) {
	src, dst := paths(t, "a.jsonl")
	data := lines(10 << 10)
	write(t, src, data)
	makeCold(t, src)
	sync(t, src, dst, Compress)
	if exists(dst) {
		t.Fatal("raw dst exists after Compress")
	}
	if got := gunzip(t, dst+".gz"); !bytes.Equal(got, data) {
		t.Fatal("gunzip(dst.gz) != src")
	}
	f, err := os.Open(dst + ".gz")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	n := len(data)
	want := fmt.Sprintf("seance1 size=%d head=%x tail=%x", n, sha256.Sum256(data[:4096]), sha256.Sum256(data[n-4096:]))
	if zr.Header.Comment != want {
		t.Fatalf("comment = %q, want %q", zr.Header.Comment, want)
	}
	globN(t, dst+".gz.tmp-*", 0)
}

func TestSyncFile_ColdNoChange(t *testing.T) {
	src, dst := paths(t, "a.jsonl")
	write(t, src, []byte("a\n"))
	makeCold(t, src)
	sync(t, src, dst, Compress)
	sync(t, src, dst, None)
	if exists(dst) {
		t.Fatal("raw dst exists after None on a cold file")
	}
	assertPreserved(t, filepath.Dir(dst), []byte("a\n"))
}

func TestSyncFile_ColdResumed(t *testing.T) {
	src, dst := paths(t, "a.jsonl")
	write(t, src, []byte("a\n"))
	makeCold(t, src)
	sync(t, src, dst, Compress)
	oldGz := read(t, dst+".gz")
	appendTo(t, src, []byte("b\n"))
	sync(t, src, dst, Generation)
	assertEqual(t, dst, []byte("a\nb\n"))
	if exists(dst + ".gz") {
		t.Fatal("dst.gz name still exists")
	}
	prev := globN(t, dst+".gz.prev-*", 1)
	assertEqual(t, prev[0], oldGz)
	assertPreserved(t, filepath.Dir(dst), []byte("a\n"))
}

func TestSyncFile_ColdResumedInterrupted(t *testing.T) {
	src, dst := paths(t, "a.jsonl")
	write(t, src, []byte("a\n"))
	makeCold(t, src)
	sync(t, src, dst, Compress)
	appendTo(t, src, []byte("b\n"))

	afterRename = func() error { return errors.New("interrupted") }
	t.Cleanup(func() { afterRename = func() error { return nil } })
	if _, err := SyncFile(src, dst); err == nil {
		t.Fatal("SyncFile returned nil error with a failing afterRename")
	}
	assertEqual(t, dst, []byte("a\nb\n"))
	if !exists(dst + ".gz") {
		t.Fatal("dst.gz removed although the run stopped after rename")
	}

	afterRename = func() error { return nil }
	sync(t, src, dst, None)
	if exists(dst + ".gz") {
		t.Fatal("dst.gz name still exists after the follow-up sync")
	}
	globN(t, dst+".gz.prev-*", 1)
	assertPreserved(t, filepath.Dir(dst), []byte("a\n"))
}

func TestSyncFile_BadGzHeader(t *testing.T) {
	gzipped := func(comment string) []byte {
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		zw.Comment = comment
		if _, err := zw.Write([]byte("a\n")); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	for name, gz := range map[string][]byte{
		"NoComment":        gzipped(""),
		"MalformedComment": gzipped("seance1 size=2 head=zz"),
		"NotGzip":          []byte("not gzip bytes\n"),
	} {
		t.Run(name, func(t *testing.T) {
			src, dst := paths(t, "a.jsonl")
			if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
				t.Fatal(err)
			}
			write(t, dst+".gz", gz)
			// The source is written after the hand-made .gz so its newer mtime sends the run past the fast path.
			write(t, src, []byte("a\n"))
			sync(t, src, dst, Generation)
			assertEqual(t, dst, []byte("a\n"))
			if exists(dst + ".gz") {
				t.Fatal("dst.gz name still exists")
			}
			prev := globN(t, dst+".gz.prev-*", 1)
			assertEqual(t, prev[0], gz)
		})
	}
}

func TestSyncFile_BothExistNoPrev(t *testing.T) {
	src, dst := paths(t, "a.jsonl")
	write(t, src, []byte("a\nb\n"))
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, dst, []byte("a\nb\n"))
	oldGz := []byte("old gz bytes")
	write(t, dst+".gz", oldGz)
	sync(t, src, dst, None)
	if exists(dst + ".gz") {
		t.Fatal("dst.gz name still exists")
	}
	prev := globN(t, dst+".gz.prev-*", 1)
	assertEqual(t, prev[0], oldGz)
}

// TestSyncFile_FailedCopyNoDuplicatePrev makes the full copy fail after the .prev link by
// occupying the tmp name (opened with O_EXCL), then checks a retry does not link the same file again.
func TestSyncFile_FailedCopyNoDuplicatePrev(t *testing.T) {
	tmpOf := func(target string) string { return target + ".tmp-" + strconv.Itoa(os.Getpid()) }
	t.Run("Raw", func(t *testing.T) {
		src, dst := paths(t, "a.jsonl")
		write(t, src, []byte("a\nb\n"))
		sync(t, src, dst, Copy)
		write(t, src, []byte("z\n"))
		write(t, tmpOf(dst), nil)
		if _, err := SyncFile(src, dst); err == nil {
			t.Fatal("SyncFile returned nil error with the tmp name taken")
		}
		assertEqual(t, dst, []byte("a\nb\n"))
		if err := os.Remove(tmpOf(dst)); err != nil {
			t.Fatal(err)
		}
		sync(t, src, dst, Generation)
		assertEqual(t, dst, []byte("z\n"))
		prev := globN(t, dst+".prev-*", 1)
		assertEqual(t, prev[0], []byte("a\nb\n"))
	})
	t.Run("Gz", func(t *testing.T) {
		src, dst := paths(t, "a.jsonl")
		write(t, src, []byte("a\n"))
		makeCold(t, src)
		sync(t, src, dst, Compress)
		oldGz := read(t, dst+".gz")
		appendTo(t, src, []byte("b\n"))
		write(t, tmpOf(dst), nil)
		if _, err := SyncFile(src, dst); err == nil {
			t.Fatal("SyncFile returned nil error with the tmp name taken")
		}
		assertEqual(t, dst+".gz", oldGz)
		if err := os.Remove(tmpOf(dst)); err != nil {
			t.Fatal(err)
		}
		sync(t, src, dst, Generation)
		assertEqual(t, dst, []byte("a\nb\n"))
		prev := globN(t, dst+".gz.prev-*", 1)
		assertEqual(t, prev[0], oldGz)
	})
}

func TestSyncFile_ColdZstNotGzipped(t *testing.T) {
	src, dst := paths(t, "rollout-1.jsonl.zst")
	write(t, src, []byte{0x28, 0xb5, 0x2f, 0xfd, 1, 2, 3})
	makeCold(t, src)
	sync(t, src, dst, Copy)
	assertEqual(t, dst, read(t, src))
	if exists(dst + ".gz") {
		t.Fatal("cold .zst was gzipped")
	}
}

func TestSyncFile_LowDisk(t *testing.T) {
	root := t.TempDir()
	srcDir := filepath.Join(root, "src")
	if err := os.MkdirAll(srcDir, 0o700); err != nil {
		t.Fatal(err)
	}
	bk := filepath.Join(root, "bk")

	// Set up existing backups while the guard is off.
	coldSrc, coldDst := filepath.Join(srcDir, "cold.jsonl"), filepath.Join(bk, "cold", "cold.jsonl")
	write(t, coldSrc, []byte("a\n"))
	makeCold(t, coldSrc)
	sync(t, coldSrc, coldDst, Compress)
	oldGz := read(t, coldDst+".gz")
	appendTo(t, coldSrc, []byte("b\n"))

	shrSrc, shrDst := filepath.Join(srcDir, "shr.jsonl"), filepath.Join(bk, "shr", "shr.jsonl")
	write(t, shrSrc, []byte("a\nb\n"))
	sync(t, shrSrc, shrDst, Copy)
	write(t, shrSrc, []byte("z\n"))

	appSrc, appDst := filepath.Join(srcDir, "app.jsonl"), filepath.Join(bk, "app", "app.jsonl")
	write(t, appSrc, []byte("a\n"))
	sync(t, appSrc, appDst, Copy)
	appendTo(t, appSrc, []byte("b\n"))

	minFreeBytes = 1 << 62
	t.Cleanup(func() { minFreeBytes = 0 })

	newSrc, newDst := filepath.Join(srcDir, "new.jsonl"), filepath.Join(bk, "new", "new.jsonl")
	write(t, newSrc, []byte("a\n"))
	if _, err := SyncFile(newSrc, newDst); !errors.Is(err, ErrLowDisk) {
		t.Fatalf("new file: err = %v, want ErrLowDisk", err)
	}
	if exists(newDst) || exists(newDst+".gz") {
		t.Fatal("new file: backup written despite low disk")
	}
	globN(t, newDst+"*.tmp-*", 0)

	if _, err := SyncFile(coldSrc, coldDst); !errors.Is(err, ErrLowDisk) {
		t.Fatalf("resumed cold: err = %v, want ErrLowDisk", err)
	}
	assertEqual(t, coldDst+".gz", oldGz)
	if exists(coldDst) {
		t.Fatal("resumed cold: raw dst written despite low disk")
	}
	globN(t, coldDst+".gz.prev-*", 0)
	globN(t, coldDst+"*.tmp-*", 0)

	if _, err := SyncFile(shrSrc, shrDst); !errors.Is(err, ErrLowDisk) {
		t.Fatalf("shrunk: err = %v, want ErrLowDisk", err)
	}
	assertEqual(t, shrDst, []byte("a\nb\n"))
	globN(t, shrDst+".prev-*", 0)
	globN(t, shrDst+".tmp-*", 0)

	sync(t, appSrc, appDst, Append)
	assertEqual(t, appDst, []byte("a\nb\n"))
}

// lockOut makes src and its backup unreadable so any open fails, restoring their permissions at cleanup.
// The chmod moves src's ctime past the backup's t0, so the backup is then stamped as if a run had
// observed src after the chmod; src's bytes are unchanged, so that is a state SyncFile can produce.
func lockOut(t *testing.T, src, backup string) {
	t.Helper()
	for _, p := range []string{src, backup} {
		if err := os.Chmod(p, 0); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(p, 0o600) }) // best effort: t.TempDir removal needs it
	}
	now := time.Now()
	if err := os.Chtimes(backup, now, now); err != nil {
		t.Fatal(err)
	}
}

func TestSyncFile_UnchangedRawSkipsReads(t *testing.T) {
	src, dst := paths(t, "a.jsonl")
	write(t, src, []byte("a\n"))
	sync(t, src, dst, Copy)
	lockOut(t, src, dst)
	sync(t, src, dst, None)
}

func TestSyncFile_UnchangedGzSkipsReads(t *testing.T) {
	src, dst := paths(t, "a.jsonl")
	write(t, src, []byte("a\n"))
	makeCold(t, src)
	sync(t, src, dst, Compress)
	lockOut(t, src, dst+".gz")
	sync(t, src, dst, None)
}

func TestSyncFile_BackupMtimeIsObservationTime(t *testing.T) {
	for _, c := range []struct {
		name     string
		setup    func(t *testing.T, src, dst string) // prepares src (and dst) so the next sync does act
		act      Action
		backup   string // suffix of the current backup after act
		detected Action // what the sync after one more source append does
	}{
		{"Copy", func(t *testing.T, src, dst string) { write(t, src, []byte("a\n")) }, Copy, "", Append},
		{"Append", func(t *testing.T, src, dst string) {
			write(t, src, []byte("a\n"))
			sync(t, src, dst, Copy)
			appendTo(t, src, []byte("b\n"))
		}, Append, "", Append},
		{"Compress", func(t *testing.T, src, dst string) {
			write(t, src, []byte("a\n"))
			makeCold(t, src)
		}, Compress, ".gz", Generation},
		{"Generation", func(t *testing.T, src, dst string) {
			write(t, src, []byte("a\nb\n"))
			sync(t, src, dst, Copy)
			write(t, src, []byte("z\n"))
		}, Generation, "", Append},
		{"GzGeneration", func(t *testing.T, src, dst string) {
			write(t, src, []byte("a\n"))
			makeCold(t, src)
			sync(t, src, dst, Compress)
			appendTo(t, src, []byte("b\n"))
		}, Generation, "", Append},
	} {
		t.Run(c.name, func(t *testing.T) {
			src, dst := paths(t, "a.jsonl")
			c.setup(t, src, dst)
			// mid is taken after the source size is measured and before the backup is written:
			// the stamp must be t0 (before the source stat), not the write's end.
			var mid time.Time
			afterSrcStat = func() { mid = time.Now() }
			t.Cleanup(func() { afterSrcStat = func() {} })
			before := time.Now()
			sync(t, src, dst, c.act)
			afterSrcStat = func() {}
			fi, err := os.Stat(dst + c.backup)
			if err != nil {
				t.Fatal(err)
			}
			if m := fi.ModTime(); m.Before(before) || !m.Before(mid) {
				t.Fatalf("backup mtime %v not in [SyncFile start %v, source size measured %v)", m, before, mid)
			}
			appendTo(t, src, []byte("c\n"))
			sfi, err := os.Stat(src)
			if err != nil {
				t.Fatal(err)
			}
			if !fi.ModTime().Before(sfi.ModTime()) {
				t.Fatalf("backup mtime %v not before the later source write %v", fi.ModTime(), sfi.ModTime())
			}
			sync(t, src, dst, c.detected)
			assertEqual(t, dst, read(t, src))
		})
	}
}

// TestSyncFile_AppendDuringCompressDetected appends to the source after its size is measured,
// while the .gz is being written. The .gz fast path has no size check, so only the t0 stamp
// (before the source stat, not the write's end) lets the next run see the appended bytes.
func TestSyncFile_AppendDuringCompressDetected(t *testing.T) {
	src, dst := paths(t, "a.jsonl")
	write(t, src, []byte("a\n"))
	makeCold(t, src)
	afterSrcStat = func() { appendTo(t, src, []byte("b\n")) }
	t.Cleanup(func() { afterSrcStat = func() {} })
	sync(t, src, dst, Compress)
	afterSrcStat = func() {}
	if got := gunzip(t, dst+".gz"); !bytes.Equal(got, []byte("a\n")) {
		t.Fatalf("gunzip(dst.gz) = %q, want the bytes before the append", got)
	}
	sync(t, src, dst, Generation)
	assertEqual(t, dst, []byte("a\nb\n"))
}

// TestSyncFile_FutureStampNotTrusted covers a wall clock set back after a write: the backup's
// stamp is then in the future, and source changes until the clock catches up must still be found.
func TestSyncFile_FutureStampNotTrusted(t *testing.T) {
	future := func(t *testing.T, path string) {
		t.Helper()
		f := time.Now().Add(time.Hour)
		if err := os.Chtimes(path, f, f); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("Raw", func(t *testing.T) {
		src, dst := paths(t, "a.jsonl")
		write(t, src, []byte("a\n"))
		sync(t, src, dst, Copy)
		future(t, dst)
		write(t, src, []byte("z\n"))
		sync(t, src, dst, Generation)
		assertEqual(t, dst, []byte("z\n"))
		assertPreserved(t, filepath.Dir(dst), []byte("a\n"))
	})
	t.Run("Gz", func(t *testing.T) {
		src, dst := paths(t, "a.jsonl")
		write(t, src, []byte("a\n"))
		makeCold(t, src)
		sync(t, src, dst, Compress)
		future(t, dst+".gz")
		appendTo(t, src, []byte("b\n"))
		sync(t, src, dst, Generation)
		assertEqual(t, dst, []byte("a\nb\n"))
		assertPreserved(t, filepath.Dir(dst), []byte("a\n"))
	})
}

func TestSyncFile_SameSizeRewriteDetected(t *testing.T) {
	src, dst := paths(t, "a.jsonl")
	write(t, src, []byte("a\n"))
	sync(t, src, dst, Copy)
	write(t, src, []byte("z\n"))
	later := time.Now().Add(time.Second)
	if err := os.Chtimes(src, later, later); err != nil {
		t.Fatal(err)
	}
	sync(t, src, dst, Generation)
	assertEqual(t, dst, []byte("z\n"))
	assertPreserved(t, filepath.Dir(dst), []byte("a\n"))
}

// TestSyncFile_BackdatedRewriteDetected sets the source mtime back after a same-size rewrite:
// the fast path compares the source's ctime, which can't be set back (design doc §7).
func TestSyncFile_BackdatedRewriteDetected(t *testing.T) {
	src, dst := paths(t, "a.jsonl")
	write(t, src, []byte("a\n"))
	sync(t, src, dst, Copy)
	write(t, src, []byte("z\n"))
	fi, err := os.Stat(dst)
	if err != nil {
		t.Fatal(err)
	}
	earlier := fi.ModTime().Add(-time.Second)
	if err := os.Chtimes(src, earlier, earlier); err != nil {
		t.Fatal(err)
	}
	sync(t, src, dst, Generation)
	assertEqual(t, dst, []byte("z\n"))
	assertPreserved(t, filepath.Dir(dst), []byte("a\n"))
}
