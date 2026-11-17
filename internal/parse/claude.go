package parse

import (
	"errors"
	"io"
)

// Claude parses a Claude Code session JSONL stream.
func Claude(r io.Reader) (Session, error) { return Session{}, errors.New("not implemented (Task 5)") }
