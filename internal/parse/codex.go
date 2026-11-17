package parse

import (
	"errors"
	"io"
)

// Codex parses a Codex rollout JSONL stream.
func Codex(r io.Reader) (Session, error) { return Session{}, errors.New("not implemented (Task 6)") }
