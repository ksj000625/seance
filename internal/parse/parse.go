// Package parse tolerantly reads metadata and text from backed-up session files.
// Unknown record types are ignored; broken lines are skipped and counted.
package parse

import (
	"errors"
	"io"
)

// Message is one user or assistant text turn.
type Message struct {
	Role string // "user" | "assistant"
	Text string
	Time string
}

// Session is what the index needs from one session file.
type Session struct {
	NativeID, ParentID, CWD, Title, StartedAt, LastActivity, HistoryMode string
	Messages                                                             []Message
	BadLines, ResponseItems                                              int
}

// Title trims the first line to 60 runes.
func Title(text string) string { panic("not implemented (Task 5)") }

// FallbackTitle returns "Session 2006-01-02 15:04" (local time).
func FallbackTitle(startedAt string) string { panic("not implemented (Task 5)") }

//lint:ignore U1000 skeleton: used in Task 5
func eachLine(r io.Reader, fn func(line []byte) bool) (bad int, err error) {
	return 0, errors.New("not implemented (Task 5)")
}
