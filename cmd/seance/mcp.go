package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/debug"
	"strings"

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
		"description": "Full-text search over the user's past Claude Code and Codex sessions, including sessions the tools have deleted. Use it when the user refers to earlier work ('last time', 'what did we decide', 'that session about X') or when context from a previous session would help. Matches the query as one exact phrase, so search for a short distinctive phrase.",
		"inputSchema": schema([]string{"query"}, map[string]any{
			"query": map[string]any{"type": "string"},
			"limit": map[string]any{"type": "integer", "minimum": 1, "maximum": 50, "default": 10},
		}),
	},
	{
		"name":        "list_sessions",
		"description": "List the user's past Claude Code and Codex sessions, newest first. Pass `project` as the current working directory to see earlier sessions of this project.",
		"inputSchema": schema(nil, map[string]any{
			"project":      map[string]any{"type": "string", "description": "exact working-directory path"},
			"harness":      map[string]any{"type": "string", "enum": []string{"claude", "codex"}},
			"deleted_only": map[string]any{"type": "boolean"},
			"limit":        map[string]any{"type": "integer", "minimum": 1, "maximum": 100, "default": 20},
		}),
	},
	{
		"name":        "read_session",
		"description": "Read the transcript of one past session found with search_sessions or list_sessions. Long transcripts come in pages; follow the offset in the last line.",
		"inputSchema": schema([]string{"key"}, map[string]any{
			"key":       map[string]any{"type": "string", "description": "session id or a prefix of 8 or more characters"},
			"offset":    map[string]any{"type": "integer", "minimum": 0, "default": 0},
			"max_chars": map[string]any{"type": "integer", "minimum": 1, "maximum": 100000, "default": 20000},
		}),
	},
}

func mcpVersion() string {
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" {
		return bi.Main.Version
	}
	return "dev"
}

// serveMCP answers newline-delimited JSON-RPC requests from in on out until in closes.
func serveMCP(c source.Config, in io.Reader, out io.Writer) error {
	sc := bufio.NewScanner(in)
	sc.Buffer(nil, 4<<20)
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
		if merr == nil && result == nil {
			reply.Result = map[string]any{}
		}
		if err := enc.Encode(reply); err != nil {
			return err
		}
	}
	return sc.Err()
}

func mcpHandle(c source.Config, req mcpRequest) (any, *mcpError) {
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
		if p.Name != "search_sessions" && p.Name != "list_sessions" && p.Name != "read_session" {
			return nil, &mcpError{-32602, "unknown tool: " + p.Name}
		}
		return mcpCallTool(c, p.Name, p.Arguments), nil
	}
	return nil, &mcpError{-32601, "method not found: " + req.Method}
}

// clampLimit applies the default and rejects non-positive values; values above max are cut to max.
func clampLimit(v *int, def, max int) (int, error) {
	switch {
	case v == nil:
		return def, nil
	case *v < 1:
		return 0, errors.New("limit must be at least 1")
	case *v > max:
		return max, nil
	}
	return *v, nil
}

func mcpCallTool(c source.Config, name string, raw json.RawMessage) mcpToolResult {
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
			return bad(err.Error())
		}
		if strings.TrimSpace(a.Query) == "" {
			return bad("query is required")
		}
		limit, err := clampLimit(a.Limit, 10, 50)
		if err != nil {
			return bad(err.Error())
		}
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
			return bad(err.Error())
		}
		if a.Harness != "" && a.Harness != "claude" && a.Harness != "codex" {
			return bad(`harness must be "claude" or "codex"`)
		}
		limit, err := clampLimit(a.Limit, 20, 100)
		if err != nil {
			return bad(err.Error())
		}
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
		}
		if err := dec(&a); err != nil {
			return bad(err.Error())
		}
		if strings.TrimSpace(a.Key) == "" {
			return bad("key is required")
		}
		if a.Offset < 0 {
			return bad("offset must not be negative")
		}
		max, err := clampLimit(a.MaxChars, 20000, 100000)
		if err != nil {
			return bad("max_chars must be at least 1")
		}
		run = func(db *index.DB) mcpToolResult { return mcpRead(c, db, a.Key, a.Offset, max) }
	}
	p := filepath.Join(c.DataDir, "state.db")
	if _, err := os.Stat(p); err != nil {
		return toolText(`no index yet; ask the user to run "seance sync"`, true)
	}
	db, err := index.OpenReadOnly(p)
	if err != nil {
		return toolText("cannot open the index: "+err.Error(), true)
	}
	defer db.Close()
	return run(db)
}

func mcpRead(c source.Config, db *index.DB, key string, offset, max int) mcpToolResult {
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
	if offset > total {
		return toolText(fmt.Sprintf("offset %d is past the end (%d characters in all)", offset, total), true)
	}
	end := offset + max
	if end >= total {
		return toolText(string(rs[offset:]), false)
	}
	return toolText(fmt.Sprintf("%s\n-- more: call read_session with offset=%d (%d characters in all) --", string(rs[offset:end]), end, total), false)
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
