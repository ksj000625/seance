package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"unicode"

	"github.com/ksj000625/seance/internal/index"
	"github.com/ksj000625/seance/internal/source"
)

const mcpInstructions = `seance keeps the user's past Claude Code and Codex sessions, including ones the tools deleted. When the user refers to earlier work, search them with search_sessions, then read one with read_session.`

var mcpVersions = map[string]bool{"2025-06-18": true, "2025-03-26": true, "2024-11-05": true}

type mcpRequest struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

type mcpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type mcpReply struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *mcpError       `json:"error,omitempty"`
}

type mcpToolResult struct {
	Content []map[string]string `json:"content"`
	IsError bool                `json:"isError"`
}

func toolText(text string, isErr bool) mcpToolResult {
	return mcpToolResult{Content: []map[string]string{{"type": "text", "text": text}}, IsError: isErr}
}

func schema(required []string, props map[string]any) map[string]any {
	s := map[string]any{"type": "object", "properties": props}
	if required != nil {
		s["required"] = required
	}
	return s
}

var mcpTools = []map[string]any{
	{
		"name":        "search_sessions",
		"description": "Full-text search over the user's past Claude Code and Codex sessions, including sessions the tools have deleted. Use it when the user refers to earlier work ('last time', 'what did we decide', 'that session about X') or when context from a previous session would help. Matches the query as one exact phrase, so search for a short distinctive phrase. Then read around a hit with read_session, passing the same phrase as query.",
		"inputSchema": schema([]string{"query"}, map[string]any{
			"query": map[string]any{"type": "string"},
			"limit": map[string]any{"type": "integer", "maximum": 50, "default": 10},
		}),
	},
	{
		"name":        "list_sessions",
		"description": "List the user's past Claude Code and Codex sessions, newest first. Pass `project` as the current working directory to see earlier sessions of this project.",
		"inputSchema": schema(nil, map[string]any{
			"project":      map[string]any{"type": "string", "description": "exact working-directory path"},
			"harness":      map[string]any{"type": "string", "enum": []string{"claude", "codex"}},
			"deleted_only": map[string]any{"type": "boolean"},
			"limit":        map[string]any{"type": "integer", "maximum": 100, "default": 20},
		}),
	},
	{
		"name":        "read_session",
		"description": "Read the transcript of one past session found with search_sessions or list_sessions. Long transcripts come in pages; follow the offset in the last line. To jump to where a phrase appears, pass it as query (and match for later occurrences) instead of offset.",
		"inputSchema": schema([]string{"key"}, map[string]any{
			"key":       map[string]any{"type": "string", "description": "session id or a prefix of 8 or more characters"},
			"offset":    map[string]any{"type": "integer", "default": 0},
			"max_chars": map[string]any{"type": "integer", "maximum": 20000, "default": 8000},
			"query":     map[string]any{"type": "string", "description": "phrase to jump to"},
			"match":     map[string]any{"type": "integer", "default": 1},
		}),
	},
}

func mcpVersion() string {
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return bi.Main.Version
	}
	return "dev"
}

// serveMCP answers newline-delimited JSON-RPC requests from in on out until in closes.
func serveMCP(c source.Config, in io.Reader, out io.Writer) error {
	sc := bufio.NewScanner(in)
	sc.Buffer(nil, 4<<20) // a line over 4 MiB ends the server on purpose: requests are small, so a client sending that is broken
	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)
	null := json.RawMessage("null")
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var req mcpRequest
		if err := json.Unmarshal(line, &req); err != nil {
			if err := enc.Encode(mcpReply{JSONRPC: "2.0", ID: null, Error: &mcpError{-32700, "parse error"}}); err != nil {
				return err
			}
			continue
		}
		if req.ID == nil {
			continue // notification
		}
		reply := mcpReply{JSONRPC: "2.0", ID: req.ID}
		result, merr := mcpHandle(c, req)
		reply.Result, reply.Error = result, merr
		if err := enc.Encode(reply); err != nil {
			return err
		}
	}
	return sc.Err()
}

func mcpHandle(c source.Config, req mcpRequest) (res any, merr *mcpError) {
	defer func() {
		if r := recover(); r != nil {
			res, merr = nil, &mcpError{-32603, fmt.Sprintf("internal error: %v", r)}
		}
	}()
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(req.Params, &p)
		v := "2025-06-18"
		if mcpVersions[p.ProtocolVersion] {
			v = p.ProtocolVersion
		}
		return map[string]any{
			"protocolVersion": v,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "seance", "version": mcpVersion()},
			"instructions":    mcpInstructions,
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": mcpTools}, nil
	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		_ = json.Unmarshal(req.Params, &p)
		r, merr := mcpCallTool(c, p.Name, p.Arguments)
		if merr != nil {
			return nil, merr
		}
		return r, nil
	}
	return nil, &mcpError{-32601, "method not found: " + req.Method}
}

// clampLimit applies the default for a missing or non-positive value and cuts values above max to max.
func clampLimit(v *int, def, max int) int {
	switch {
	case v == nil || *v <= 0:
		return def
	case *v > max:
		return max
	}
	return *v
}

// A variable so tests can make a tool call panic.
var mcpCallTool = func(c source.Config, name string, raw json.RawMessage) (mcpToolResult, *mcpError) {
	bad := func(msg string) mcpToolResult { return toolText("invalid arguments: "+msg, true) }
	dec := func(v any) error {
		if len(raw) == 0 || string(raw) == "null" {
			return nil
		}
		return json.Unmarshal(raw, v)
	}
	var run func(db *index.DB) mcpToolResult
	switch name {
	case "search_sessions":
		var a struct {
			Query string `json:"query"`
			Limit *int   `json:"limit"`
		}
		if err := dec(&a); err != nil {
			return bad(err.Error()), nil
		}
		if strings.TrimSpace(a.Query) == "" {
			return bad("query is required"), nil
		}
		limit := clampLimit(a.Limit, 10, 50)
		run = func(db *index.DB) mcpToolResult {
			hits, err := db.Search(a.Query, limit)
			if err != nil {
				return toolText("search failed: "+err.Error(), true)
			}
			if len(hits) == 0 {
				return toolText("no sessions match", false)
			}
			var lines []string
			for _, h := range hits {
				lines = append(lines, formatSessionLine(h.Session.NativeID, h.Session), "    "+strings.Join(strings.Fields(h.Snippet), " "))
			}
			return toolText(strings.Join(lines, "\n"), false)
		}
	case "list_sessions":
		var a struct {
			Project     string `json:"project"`
			Harness     string `json:"harness"`
			DeletedOnly bool   `json:"deleted_only"`
			Limit       *int   `json:"limit"`
		}
		if err := dec(&a); err != nil {
			return bad(err.Error()), nil
		}
		if a.Harness != "" && a.Harness != "claude" && a.Harness != "codex" {
			return bad(`harness must be "claude" or "codex"`), nil
		}
		limit := clampLimit(a.Limit, 20, 100)
		run = func(db *index.DB) mcpToolResult {
			rows, err := db.List(index.ListFilter{Project: a.Project, Harness: a.Harness, DeletedOnly: a.DeletedOnly})
			if err != nil {
				return toolText("list failed: "+err.Error(), true)
			}
			if len(rows) == 0 {
				return toolText("no sessions", false)
			}
			more := len(rows) - limit
			if more > 0 {
				rows = rows[:limit]
			}
			var lines []string
			for _, s := range rows {
				lines = append(lines, formatSessionLine(s.NativeID, s))
			}
			if more > 0 {
				lines = append(lines, fmt.Sprintf("%d more not shown", more))
			}
			return toolText(strings.Join(lines, "\n"), false)
		}
	case "read_session":
		var a struct {
			Key      string `json:"key"`
			Offset   int    `json:"offset"`
			MaxChars *int   `json:"max_chars"`
			Query    string `json:"query"`
			Match    *int   `json:"match"`
		}
		if err := dec(&a); err != nil {
			return bad(err.Error()), nil
		}
		if strings.TrimSpace(a.Key) == "" {
			return bad("key is required"), nil
		}
		if a.Offset < 0 {
			return bad("offset must not be negative"), nil
		}
		if strings.TrimSpace(a.Query) == "" {
			a.Query = ""
		}
		if a.Query != "" && a.Offset > 0 {
			return bad("pass offset or query, not both"), nil
		}
		max := clampLimit(a.MaxChars, 8000, 20000)
		match := clampLimit(a.Match, 1, math.MaxInt)
		run = func(db *index.DB) mcpToolResult { return mcpRead(c, db, a.Key, a.Offset, max, a.Query, match) }
	default:
		return mcpToolResult{}, &mcpError{-32602, "unknown tool: " + name}
	}
	p := filepath.Join(c.DataDir, "state.db")
	if _, err := os.Stat(p); errors.Is(err, fs.ErrNotExist) {
		return toolText(`no index yet; ask the user to run "seance sync"`, true), nil
	} else if err != nil {
		return toolText("cannot open the index: "+err.Error(), true), nil
	}
	db, err := index.OpenReadOnly(p)
	if err != nil {
		return toolText("cannot open the index: "+err.Error(), true), nil
	}
	defer db.Close()
	return run(db), nil
}

// findMatches returns the rune positions of non-overlapping, case-insensitive occurrences of query in text.
// It lowers rune by rune so positions index the original text.
func findMatches(text []rune, query string) []int {
	q := []rune(query)
	for i, r := range q {
		q[i] = unicode.ToLower(r)
	}
	low := make([]rune, len(text))
	for i, r := range text {
		low[i] = unicode.ToLower(r)
	}
	var pos []int
	for i := 0; len(q) > 0 && i+len(q) <= len(low); {
		if slices.Equal(low[i:i+len(q)], q) {
			pos = append(pos, i)
			i += len(q)
		} else {
			i++
		}
	}
	return pos
}

func mcpRead(c source.Config, db *index.DB, key string, offset, max int, query string, match int) mcpToolResult {
	s, err := db.Resolve(key)
	var amb *index.AmbiguousError
	switch {
	case errors.As(err, &amb):
		lines := []string{"ambiguous key, candidates:"}
		for _, s := range amb.Candidates {
			lines = append(lines, formatSessionLine(s.NativeID, s))
		}
		return toolText(strings.Join(lines, "\n"), true)
	case errors.Is(err, index.ErrNotFound):
		return toolText("no session matches "+key, true)
	case err != nil:
		return toolText("read failed: "+err.Error(), true)
	}
	var buf bytes.Buffer
	if err := index.WriteTranscript(c, s, &buf); err != nil {
		return toolText("cannot read the backup: "+err.Error(), true)
	}
	rs := []rune(buf.String())
	total := len(rs)
	if query != "" {
		ms := findMatches(rs, query)
		if len(ms) == 0 {
			// search_sessions credits subagent hits to the parent, so point the model at the subagent.
			var ids []string
			kids, _ := db.Children(s.Key)
			for _, k := range kids {
				var kb bytes.Buffer
				if index.WriteTranscript(c, k, &kb) == nil && len(findMatches([]rune(kb.String()), query)) > 0 {
					ids = append(ids, k.NativeID)
				}
			}
			switch len(ids) {
			case 0:
			case 1:
				return toolText(fmt.Sprintf("%q does not appear in this session but appears in its subagent session %s; read it with read_session key=%s query=%q", query, ids[0], ids[0], query), true)
			default:
				return toolText(fmt.Sprintf("%q does not appear in this session but appears in its subagent sessions %s; read one with read_session key=%s query=%q", query, strings.Join(ids, ", "), ids[0], query), true)
			}
			return toolText(fmt.Sprintf("%q does not appear in this session (%d characters)", query, total), true)
		}
		if match > len(ms) {
			return toolText(fmt.Sprintf("only %d matches for %q", len(ms), query), true)
		}
		pos := ms[match-1]
		start := pos - max/4
		if start < 0 {
			start = 0
		}
		end := min(start+max, total)
		head := fmt.Sprintf("-- match %d of %d for %q at character %d; characters %d-%d of %d", match, len(ms), query, pos, start, end, total)
		if match < len(ms) {
			head += fmt.Sprintf("; next match: read_session query=%q match=%d", query, match+1)
		}
		out := head + " --\n" + string(rs[start:end])
		if end < total {
			out += fmt.Sprintf("\n-- more: call read_session with offset=%d (%d characters in all) --", end, total)
		}
		return toolText(out, false)
	}
	if offset > total {
		return toolText(fmt.Sprintf("offset %d is past the end (%d characters in all)", offset, total), true)
	}
	end := offset + max
	if end >= total {
		return toolText(string(rs[offset:]), false)
	}
	return toolText(fmt.Sprintf("-- characters %d-%d of %d; next: read_session offset=%d --\n%s\n-- more: call read_session with offset=%d (%d characters in all) --", offset, end, total, end, string(rs[offset:end]), end, total), false)
}

func runMCP(args []string) int {
	if len(args) != 0 {
		fmt.Fprintln(os.Stderr, "usage: seance mcp")
		return 2
	}
	c, err := loadConfig()
	if err != nil {
		fmt.Fprintln(os.Stderr, "mcp:", err)
		return 1
	}
	if err := serveMCP(c, os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "mcp:", err)
		return 1
	}
	return 0
}
