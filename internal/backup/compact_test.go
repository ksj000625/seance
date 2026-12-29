package backup

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// compacted backs up lines(2000) and compacts the raw backup.
func compacted(t *testing.T) (src, dst string) {
	t.Helper()
	src, dst = paths(t, "a.jsonl")
	write(t, src, lines(2000))
	sync(t, src, dst, Copy)
	if err := compactFile(dst, time.Now()); err != nil {
		t.Fatalf("compactFile: %v", err)
	}
	return src, dst
}

func TestCompactFile_Replaces(t *testing.T) {
	src, dst := compacted(t)
	if exists(dst) {
		t.Fatal("raw dst still exists after compaction")
	}
	if got := gunzip(t, dst+".gz"); !bytes.Equal(got, lines(2000)) {
		t.Fatal("dst.gz does not decompress to the raw bytes")
	}
	globN(t, dst+".gz.tmp-*", 0)
	sync(t, src, dst, None)
	if exists(dst) {
		t.Fatal("sync of an idle source recreated the raw dst")
	}
}

func TestCompactFile_CheckFailsKeepsRaw(t *testing.T) {
	afterGzFill = func(tmp string) { appendTo(t, tmp, []byte("x")) }
	t.Cleanup(func() { afterGzFill = func(string) {} })
	src, dst := paths(t, "a.jsonl")
	write(t, src, lines(2000))
	sync(t, src, dst, Copy)

	if err := compactFile(dst, time.Now()); err == nil {
		t.Fatal("compactFile returned nil error for a corrupt dst.gz")
	}
	assertEqual(t, dst, lines(2000))
	if exists(dst + ".gz") {
		t.Fatal("dst.gz renamed into place although the check failed")
	}
	globN(t, filepath.Join(filepath.Dir(dst), "*.tmp-*"), 0)
}

func TestCompactFile_InterruptedBeforeRemove(t *testing.T) {
	beforeRawRemove = func() error { return errors.New("interrupted") }
	t.Cleanup(func() { beforeRawRemove = func() error { return nil } })
	src, dst := paths(t, "a.jsonl")
	write(t, src, lines(2000))
	sync(t, src, dst, Copy)

	if err := compactFile(dst, time.Now()); err == nil {
		t.Fatal("compactFile returned nil error with a failing beforeRawRemove")
	}
	if !exists(dst) || !exists(dst+".gz") {
		t.Fatal("want both dst and dst.gz after the interrupted compaction")
	}
	if !bytes.Equal(gunzip(t, dst+".gz"), read(t, dst)) {
		t.Fatal("dst.gz differs from dst")
	}

	beforeRawRemove = func() error { return nil }
	sync(t, src, dst, None)
	if exists(dst) {
		t.Fatal("sync did not finish the compaction")
	}
	globN(t, dst+".gz.prev-*", 0)
	if !bytes.Equal(gunzip(t, dst+".gz"), lines(2000)) {
		t.Fatal("dst.gz does not hold the source bytes")
	}
}

func TestSyncFile_BothExistHeaderMatchBodyDiffers(t *testing.T) {
	src, dst := paths(t, "a.jsonl")
	write(t, src, lines(50))
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, dst, lines(50))
	writeHeaderMatchGz(t, dst, []byte("other\n"))

	if _, err := SyncFile(src, dst); err != nil {
		t.Fatalf("SyncFile: %v", err)
	}
	assertEqual(t, dst, lines(50))
	globN(t, dst+".gz.prev-*", 1)
	if exists(dst + ".gz") {
		t.Fatal("dst.gz name still exists")
	}
}

// writeHeaderMatchGz writes dst.gz with dst's header record but body as its content.
func writeHeaderMatchGz(t *testing.T, dst string, body []byte) {
	t.Helper()
	f, err := os.Open(dst)
	if err != nil {
		t.Fatal(err)
	}
	fi, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	comment, err := gzComment(f, fi.Size())
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	zw.Comment = comment
	if _, err := zw.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	write(t, dst+".gz", b.Bytes())
}

func TestCompactFile_RefusesExistingGz(t *testing.T) {
	src, dst := paths(t, "a.jsonl")
	write(t, src, lines(2000))
	sync(t, src, dst, Copy)
	write(t, dst+".gz", []byte("keep"))

	if err := compactFile(dst, time.Now()); err == nil {
		t.Fatal("compactFile returned nil error with dst.gz already present")
	}
	assertEqual(t, dst, lines(2000))
	assertEqual(t, dst+".gz", []byte("keep"))
}

func TestGzEqual(t *testing.T) {
	data := lines(200 << 10)
	gz := func(b []byte) []byte {
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		if _, err := zw.Write(b); err != nil {
			t.Fatal(err)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	full := gz(data)
	corrupt := bytes.Clone(full)
	corrupt[len(corrupt)/2] ^= 0xff
	tests := []struct {
		name    string
		gz, raw []byte
		want    bool
	}{
		{"equal", full, data, true},
		{"gz is a prefix of raw", gz(data[:len(data)-1]), data, false},
		{"raw is a prefix of gz", full, data[:len(data)-1], false},
		{"stream truncated", full[:len(full)/2], data, false},
		{"trailer truncated", full[:len(full)-4], data, false},
		{"byte corrupted", corrupt, data, false},
		{"both empty", gz(nil), nil, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			gzPath, rawPath := filepath.Join(dir, "a.gz"), filepath.Join(dir, "a")
			write(t, gzPath, tt.gz)
			write(t, rawPath, tt.raw)
			got, err := gzEqual(gzPath, rawPath)
			if err != nil {
				t.Fatalf("gzEqual: %v", err)
			}
			if got != tt.want {
				t.Fatalf("gzEqual = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestCompactFile_ThenResumed(t *testing.T) {
	src, dst := compacted(t)
	appendTo(t, src, []byte("more\n"))
	sync(t, src, dst, Generation)
	assertEqual(t, dst, append(lines(2000), "more\n"...))
	globN(t, dst+".gz.prev-*", 1)
	assertPreserved(t, filepath.Dir(dst), lines(2000))
}

func TestCompactFile_LowDisk(t *testing.T) {
	src, dst := paths(t, "a.jsonl")
	write(t, src, lines(2000))
	sync(t, src, dst, Copy)
	minFreeBytes = 1 << 62
	t.Cleanup(func() { minFreeBytes = 0 })

	if err := compactFile(dst, time.Now()); !errors.Is(err, ErrLowDisk) {
		t.Fatalf("compactFile = %v, want ErrLowDisk", err)
	}
	assertEqual(t, dst, lines(2000))
	if exists(dst + ".gz") {
		t.Fatal("dst.gz written although disk is low")
	}
}

func TestCompactable(t *testing.T) {
	now := time.Now()
	day := 24 * time.Hour
	tests := []struct {
		name  string
		file  string
		t0    time.Time
		setup func(t *testing.T, src, dst string)
		want  bool
	}{
		{"idle, source unchanged", "a.jsonl", now.Add(8 * day), nil, true},
		{"not idle yet", "a.jsonl", now.Add(6 * day), nil, false},
		{"source grew", "a.jsonl", now.Add(8 * day), func(t *testing.T, src, _ string) { appendTo(t, src, []byte("b\n")) }, false},
		// Same size, rewritten after the backup: only the ctime check (upToDate) can refuse it.
		{"source rewritten, same size", "a.jsonl", now.Add(8 * day), func(t *testing.T, src, _ string) { write(t, src, []byte("b\n")) }, false},
		{"source missing", "a.jsonl", now.Add(8 * day), func(t *testing.T, src, _ string) {
			if err := os.Remove(src); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"gz already exists", "a.jsonl", now.Add(8 * day), func(t *testing.T, _, dst string) { write(t, dst+".gz", nil) }, false},
		{"gz already exists, source missing", "a.jsonl", now.Add(8 * day), func(t *testing.T, src, dst string) {
			write(t, dst+".gz", nil)
			if err := os.Remove(src); err != nil {
				t.Fatal(err)
			}
		}, true},
		{"mtime after t0", "a.jsonl", now.Add(-time.Hour), nil, false},
		{"zst", "a.jsonl.zst", now.Add(8 * day), nil, false},
		{"gz", "a.jsonl.gz", now.Add(8 * day), nil, false},
		{"prev", "a.jsonl.prev-20260101T000000-1", now.Add(8 * day), nil, false},
		{"tmp", "a.jsonl.tmp-1", now.Add(8 * day), nil, false},
		{".lock", ".lock", now.Add(8 * day), nil, false},
		{"not a session file", ".DS_Store", now.Add(8 * day), nil, false},
		{"source dir unreadable", "a.jsonl", now.Add(8 * day), func(t *testing.T, src, _ string) {
			if os.Geteuid() == 0 {
				t.Skip("root ignores directory permissions")
			}
			dir := filepath.Dir(src)
			if err := os.Chmod(dir, 0); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.Chmod(dir, 0o700) })
		}, false},
		// Source missing too, so only the file-type check can refuse these.
		{"directory", "a.jsonl", now.Add(8 * day), func(t *testing.T, src, dst string) {
			for _, err := range []error{os.Remove(src), os.Remove(dst), os.Mkdir(dst, 0o700)} {
				if err != nil {
					t.Fatal(err)
				}
			}
		}, false},
		{"symlink", "a.jsonl", now.Add(8 * day), func(t *testing.T, src, dst string) {
			target := filepath.Join(filepath.Dir(dst), "target")
			for _, err := range []error{os.Remove(src), os.Rename(dst, target), os.Symlink(target, dst)} {
				if err != nil {
					t.Fatal(err)
				}
			}
		}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			src, dst := paths(t, tt.file)
			write(t, src, []byte("a\n"))
			sync(t, src, dst, Copy)
			if tt.setup != nil {
				tt.setup(t, src, dst)
			}
			got, err := compactable(dst, src, tt.t0)
			if err != nil {
				t.Fatalf("compactable: %v", err)
			}
			if got != tt.want {
				t.Fatalf("compactable = %v, want %v", got, tt.want)
			}
		})
	}
}

// The header record's windows: the whole file under edgeSize, overlapping between edgeSize and twice it.
func TestGzComment_Windows(t *testing.T) {
	for _, size := range []int{0, 10, edgeSize, edgeSize + 904, 3 * edgeSize} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			data := make([]byte, size)
			for i := range data {
				data[i] = byte(i % 251)
			}
			p := filepath.Join(t.TempDir(), "a.jsonl")
			if err := os.WriteFile(p, data, 0o600); err != nil {
				t.Fatal(err)
			}
			f, err := os.Open(p)
			if err != nil {
				t.Fatal(err)
			}
			got, err := gzComment(f, int64(size))
			f.Close()
			n := min(edgeSize, size)
			want := fmt.Sprintf("seance1 size=%d head=%x tail=%x", size, sha256.Sum256(data[:n]), sha256.Sum256(data[size-n:]))
			if err != nil || got != want {
				t.Errorf("%q, %v; want %q", got, err, want)
			}
		})
	}
}
