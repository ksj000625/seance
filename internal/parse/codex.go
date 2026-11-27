package parse

import (
	"encoding/json"
	"io"
	"regexp"
	"strings"
)

type codexLine struct {
	Timestamp string `json:"timestamp"`
	Type      string `json:"type"`
	Payload   struct {
		Type           string          `json:"type"`
		Role           string          `json:"role"`
		Content        json.RawMessage `json:"content"`
		ID             string          `json:"id"`
		ParentThreadID string          `json:"parent_thread_id"`
		CWD            string          `json:"cwd"`
		Timestamp      string          `json:"timestamp"`
		HistoryMode    string          `json:"history_mode"`
	} `json:"payload"`
}

// Tags of machine-injected user blocks; each is removed as a <tag>...</tag> pair.
var codexMachineTags = []string{"environment_context", "user_instructions", "permissions instructions", "recommended_plugins",
	// Slash-command wrappers, as in Claude sessions.
	"command-name", "command-message", "command-args"}

var codexMachineBlocks = func() []*regexp.Regexp {
	var res []*regexp.Regexp
	for _, t := range codexMachineTags {
		q := regexp.QuoteMeta(t)
		res = append(res, regexp.MustCompile(`(?s)<`+q+`>.*?</`+q+`>`))
	}
	return res
}()

func stripMachineBlocks(text string) string {
	for _, re := range codexMachineBlocks {
		text = re.ReplaceAllString(text, "")
	}
	return strings.TrimSpace(text)
}

// Codex parses a Codex rollout JSONL stream.
func Codex(r io.Reader) (Session, error) {
	var s Session
	bad, err := eachLine(r, func(line []byte) bool {
		var l codexLine
		if json.Unmarshal(line, &l) != nil {
			return false
		}
		if l.Timestamp != "" {
			s.LastActivity = l.Timestamp
		}
		switch l.Type {
		case "session_meta":
			if s.NativeID != "" {
				return true // only the first session_meta describes this rollout
			}
			p := l.Payload
			s.NativeID, s.ParentID, s.CWD, s.StartedAt, s.HistoryMode = p.ID, p.ParentThreadID, p.CWD, p.Timestamp, p.HistoryMode
		case "response_item":
			s.ResponseItems++
			p := l.Payload
			if p.Type != "message" || p.Role != "user" && p.Role != "assistant" {
				return true
			}
			text := codexText(p.Content)
			if p.Role == "user" {
				text = stripMachineBlocks(text)
			}
			if strings.TrimSpace(text) == "" {
				return true
			}
			if p.Role == "user" && s.Title == "" {
				s.Title = Title(text)
			}
			s.Messages = append(s.Messages, Message{Role: p.Role, Text: text, Time: l.Timestamp})
		}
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

// codexText joins the input_text/output_text elements; one malformed element must not drop the rest.
func codexText(raw json.RawMessage) string {
	var elems []json.RawMessage
	if json.Unmarshal(raw, &elems) != nil {
		return ""
	}
	var parts []string
	for _, e := range elems {
		var b struct {
			Type string `json:"type"`
			Text string `json:"text"`
		}
		if json.Unmarshal(e, &b) == nil && (b.Type == "input_text" || b.Type == "output_text") {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n")
}
