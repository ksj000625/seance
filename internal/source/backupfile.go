package source

import (
	"errors"
	"io"
)

// OpenBackup opens a backup file for reading. Compressed backups (".gz" and their ".gz.prev-"
// generations) are detected by the gzip magic bytes and decompressed transparently.
func OpenBackup(path string) (io.ReadCloser, error) {
	return nil, errors.New("not implemented (Task 7)")
}

// SourceRel maps a backup path relative to backups/<harness>/ to the source's relative path.
// Every rule that derives meaning from a backup's name must go through it.
func SourceRel(backupRel string) string { panic("not implemented (Task 7)") }
