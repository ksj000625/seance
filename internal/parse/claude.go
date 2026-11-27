package parse

import (
	"encoding/json"
	"io"
	"strings"
)

// claudeLine: a wrong type in these fields makes the line bad; unexpected content shapes are ignored.
type claudeLine struct {
	Type      string `json:"type"`
	IsMeta    bool   `json:"isMeta"`
	SessionID string `json:"sessionId"`
	CWD       string `json:"cwd"`
	Timestamp string `json:"timestamp"`
	Message   struct {
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

// Injected user text; these turns are neither titles nor messages.
var claudeInjected = []string{"<command-", "<local-command-", "<system-reminder>", "Caveat:"}

// Claude parses a Claude Code session JSONL stream.
func Claude(r io.Reader) (Session, error) {
	var s Session
	bad, err := eachLine(r, func(line []byte) bool {
		var l claudeLine
		if json.Unmarshal(line, &l) != nil {
			return false
		}
		if s.NativeID == "" {
			s.NativeID = l.SessionID
		}
		if s.CWD == "" {
			s.CWD = l.CWD
		}
		if l.Timestamp != "" {
			if s.StartedAt == "" {
				s.StartedAt = l.Timestamp
			}
			s.LastActivity = l.Timestamp
		}
		if l.Type != "user" && l.Type != "assistant" {
			return true
		}
		text := claudeText(l.Message.Content)
		if text == "" || l.Type == "user" && (l.IsMeta || injected(text)) {
			return true
		}
		if l.Type == "user" && s.Title == "" {
			s.Title = Title(text)
		}
		s.Messages = append(s.Messages, Message{Role: l.Type, Text: text, Time: l.Timestamp})
		return true
	})
	s.BadLines = bad
	if err != nil {
		return Session{}, err
	}
	if s.Title == "" {
		s.Title = FallbackTitle(s.StartedAt)
	}
	return s, nil
}

func injected(text string) bool {
	t := strings.TrimSpace(text)
	for _, p := range claudeInjected {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	return false
}

// claudeText returns a string content as is, or the joined text blocks of an array.
func claudeText(raw json.RawMessage) string {
	var str string
	if json.Unmarshal(raw, &str) == nil {
		return str
	}
	var elems []json.RawMessage
	if json.Unmarshal(raw, &elems) != nil {
		return ""
	}
	var parts []string
	for _, e := range elems {
		// One malformed block must not drop the turn's other text blocks.
		var b struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(e, &b) == nil && b.Type == "text" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}
