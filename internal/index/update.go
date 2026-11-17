package index

import (
	"errors"
	"io"

	"github.com/ksj000625/seance/internal/source"
)

// UpdateReport summarizes one Update.
type UpdateReport struct {
	Parsed, Failed int
	Warnings       []string
}

// Update reparses backup files whose size changed and refreshes sessions and source_present.
func (db *DB) Update(c source.Config, log io.Writer) (UpdateReport, error) {
	return UpdateReport{}, errors.New("not implemented (Task 7)")
}

// Warnings computes warnings such as suspected Codex source-of-truth drift. Shared by Update and doctor.
func (db *DB) Warnings(c source.Config) ([]string, error) {
	return nil, errors.New("not implemented (Task 10)")
}
