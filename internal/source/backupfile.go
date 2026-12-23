package source

import (
	"bufio"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// OpenBackup opens a backup file for reading. Compressed backups (".gz" and their ".gz.prev-"
// generations) are detected by the gzip magic bytes and decompressed transparently.
func OpenBackup(path string) (io.ReadCloser, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) && !strings.HasSuffix(path, ".gz") {
		// The index may predate the compaction that replaced the raw name with path.gz (#20).
		if g, gerr := os.Open(path + ".gz"); gerr == nil {
			f, err = g, nil
		}
	}
	if err != nil {
		return nil, err
	}
	br := bufio.NewReader(f)
	if magic, _ := br.Peek(2); len(magic) == 2 && magic[0] == 0x1f && magic[1] == 0x8b {
		zr, err := gzip.NewReader(br)
		if err != nil {
			f.Close()
			return nil, fmt.Errorf("open gzip %s: %w", path, err)
		}
		return readCloser{zr, f}, nil
	}
	return readCloser{br, f}, nil
}

type readCloser struct {
	io.Reader
	f *os.File
}

func (r readCloser) Close() error { return r.f.Close() }

// SourceRel maps a backup path relative to backups/<harness>/ to the source's relative path.
// Every rule that derives meaning from a backup's name must go through it.
func SourceRel(backupRel string) string { return strings.TrimSuffix(backupRel, ".gz") }

// WalkBackups walks backups/<h> like filepath.WalkDir. WalkDir Lstats its root, so a symlinked
// backups/<h> would look empty: the directory is resolved first, and fn still gets paths under
// the configured backups/<h>, so logs and warnings show that path. A missing directory, or a
// symlink to one, returns an error wrapping fs.ErrNotExist without calling fn.
func WalkBackups(c Config, h Harness, fn fs.WalkDirFunc) error {
	top := c.BackupPath(h, "")
	base, err := filepath.EvalSymlinks(top)
	if err != nil {
		return err
	}
	return filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
		return fn(top+path[len(base):], d, err) // WalkDir paths all start with base
	})
}
