package backup

import (
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// beforeRawRemove runs after dst.gz is renamed into place and its directory fsynced, before the raw
// dst name is removed. TestCompactFile_InterruptedBeforeRemove makes it fail.
var beforeRawRemove = func() error { return nil }

// afterGzFill runs on the fsynced temp .gz before it is checked. TestCompactFile_CheckFailsKeepsRaw corrupts it.
var afterGzFill = func(tmp string) {}

// compactable reports whether the raw backup dst is idle enough to compact (design doc for #20, "Candidate").
// A missing src counts as idle.
func compactable(dst, src string, t0 time.Time) (bool, error) {
	name := filepath.Base(dst)
	for _, s := range []string{".gz", ".zst"} {
		if strings.HasSuffix(name, s) {
			return false, nil
		}
	}
	if name == ".lock" || strings.Contains(name, ".prev-") || strings.Contains(name, ".tmp-") {
		return false, nil
	}
	dfi, err := os.Lstat(dst) // Lstat: a symlink is not a backup we wrote
	if err != nil {
		return false, err
	}
	if !dfi.Mode().IsRegular() {
		return false, nil
	}
	if m := dfi.ModTime(); m.After(t0) || t0.Sub(m) <= coldAfter {
		return false, nil
	}
	if _, err := os.Stat(dst + ".gz"); err == nil {
		return false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	sfi, err := os.Stat(src)
	if errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return sfi.Size() == dfi.Size() && upToDate(sfi, dfi, t0), nil
}

// compactFile replaces the raw backup dst with dst.gz. The dst name is removed only after the temp
// .gz decompresses to exactly dst, is renamed into place, and the directory is fsynced.
func compactFile(dst string, t0 time.Time) error {
	if err := compact(dst, t0); err != nil {
		return fmt.Errorf("compact %s: %w", dst, err)
	}
	return nil
}

func compact(dst string, t0 time.Time) error {
	f, err := os.Open(dst)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	gz := dst + ".gz"
	if err := checkSpace(gz, fi.Size()); err != nil {
		return err
	}
	err = compressCopy(f, fi.Size(), gz, t0, func(tmp string) error {
		afterGzFill(tmp)
		same, err := gzEqual(tmp, dst)
		if err == nil && !same {
			err = errors.New("compressed copy differs from the raw backup")
		}
		return err
	})
	if err != nil {
		return err
	}
	dir := filepath.Dir(dst)
	if err := syncDir(dir); err != nil {
		return err
	}
	if err := beforeRawRemove(); err != nil {
		return err
	}
	// Allowed removal: dst's bytes are proven to be in the fsynced, renamed dst.gz.
	if err := os.Remove(dst); err != nil {
		return err
	}
	return syncDir(dir)
}

// gzEqual reports whether a full decompression of gz equals raw byte for byte. A corrupt or
// truncated gzip stream reports false.
func gzEqual(gz, raw string) (bool, error) {
	gf, err := os.Open(gz)
	if err != nil {
		return false, err
	}
	defer gf.Close()
	rf, err := os.Open(raw)
	if err != nil {
		return false, err
	}
	defer rf.Close()
	zr, err := gzip.NewReader(gf)
	if err != nil {
		return false, nil
	}
	got := make([]byte, 64<<10)
	want := make([]byte, len(got))
	for {
		// Read, not io.ReadFull: ReadFull would turn a truncated stream's ErrUnexpectedEOF into a clean end.
		n, zerr := zr.Read(got)
		if n > 0 {
			if _, err := io.ReadFull(rf, want[:n]); errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				return false, nil
			} else if err != nil {
				return false, err
			}
			if !bytes.Equal(got[:n], want[:n]) {
				return false, nil
			}
		}
		if zerr == io.EOF {
			break
		}
		if zerr != nil {
			return false, nil
		}
	}
	n, err := rf.Read(want[:1])
	if n > 0 {
		return false, nil
	}
	if err == io.EOF {
		return true, nil
	}
	return false, err
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
