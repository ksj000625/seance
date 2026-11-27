// Package parse tolerantly reads metadata and text from backed-up session files.
// Unknown record types are ignored; broken lines are skipped and counted.
package parse

import (
	"bufio"
	"bytes"
	"io"
	"strings"
	"time"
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
func Title(text string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	line = strings.TrimSpace(line)
	if r := []rune(line); len(r) > 60 {
		return string(r[:60]) + "…"
	}
	return line
}

// FallbackTitle returns "Session 2006-01-02 15:04" (local time).
func FallbackTitle(startedAt string) string {
	t, err := time.Parse(time.RFC3339, startedAt)
	if err != nil {
		return "Session"
	}
	return "Session " + t.Local().Format("2006-01-02 15:04")
}

// eachLine calls fn for every line; lines can be several MB, so no bufio.Scanner.
// bad counts lines for which fn returned false (JSON failure).
func eachLine(r io.Reader, fn func(line []byte) bool) (bad int, err error) {
	br := bufio.NewReader(r)
	for {
		line, rerr := br.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 && !fn(line) {
			bad++
		}
		if rerr == io.EOF {
			return bad, nil
		}
		if rerr != nil {
			return bad, rerr
		}
	}
}
