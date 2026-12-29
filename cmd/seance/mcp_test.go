package main

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/ksj000625/seance/internal/index"
	"github.com/ksj000625/seance/internal/source"
)

// mcpCall feeds request lines to serveMCP and returns each reply line decoded.
func mcpCall(t *testing.T, c source.Config, lines ...string) []map[string]any {
	t.Helper()
	var out strings.Builder
	if err := serveMCP(c, strings.NewReader(strings.Join(lines, "\n")+"\n"), &out); err != nil {
		t.Fatal(err)
	}
	var res []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if l == "" {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("bad reply %q: %v", l, err)
		}
		res = append(res, m)
	}
	return res
}

// toolCall runs one tools/call and returns its text and isError.
func toolCall(t *testing.T, c source.Config, name, args string) (string, bool) {
	t.Helper()
	r := mcpCall(t, c, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"`+name+`","arguments":`+args+`}}`)
	return resultText(t, r[0])
}

func resultText(t *testing.T, m map[string]any) (string, bool) {
	t.Helper()
	res, ok := m["result"].(map[string]any)
	if !ok {
		t.Fatalf("no result: %v", m)
	}
	content := res["content"].([]any)
	return content[0].(map[string]any)["text"].(string), res["isError"].(bool)
}

func TestServeMCP_Initialize(t *testing.T) {
	c := homeConfig(t)
	for in, want := range map[string]string{"2025-03-26": "2025-03-26", "1999-01-01": "2025-06-18"} {
		r := mcpCall(t, c, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"`+in+`"}}`)
		res := r[0]["result"].(map[string]any)
		if res["protocolVersion"] != want {
			t.Errorf("version for %s = %v, want %s", in, res["protocolVersion"], want)
		}
		if res["serverInfo"].(map[string]any)["name"] != "seance" {
			t.Errorf("serverInfo = %v", res["serverInfo"])
		}
		if _, ok := res["capabilities"].(map[string]any)["tools"]; !ok {
			t.Errorf("capabilities = %v", res["capabilities"])
		}
	}
}

func TestServeMCP_EchoesID(t *testing.T) {
	c := homeConfig(t)
	var out strings.Builder
	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":"abc","method":"ping"}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","method":"ping"}`,
		``,
		`{"jsonrpc":"2.0","id":0,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":7,"method":"ping"}`,
	}, "\n") + "\n"
	if err := serveMCP(c, strings.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("got %d lines: %q", len(lines), lines)
	}
	for i, id := range []string{`"abc"`, `0`, `7`} {
		var m struct {
			ID json.RawMessage `json:"id"`
		}
		if err := json.Unmarshal([]byte(lines[i]), &m); err != nil || string(m.ID) != id {
			t.Errorf("line %d id = %s, want %s", i, m.ID, id)
		}
	}
}

func TestServeMCP_Errors(t *testing.T) {
	c := homeConfig(t)
	r := mcpCall(t, c,
		`not json`,
		`{"jsonrpc":"2.0","id":1,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":2,"method":"foo/bar"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"nope"}}`)
	code := func(m map[string]any) float64 { return m["error"].(map[string]any)["code"].(float64) }
	if code(r[0]) != -32700 || r[0]["id"] != nil {
		t.Errorf("parse error reply = %v", r[0])
	}
	if res, ok := r[1]["result"].(map[string]any); !ok || len(res) != 0 {
		t.Errorf("ping after garbage = %v", r[1])
	}
	if code(r[2]) != -32601 {
		t.Errorf("unknown method = %v", r[2])
	}
	if code(r[3]) != -32602 || !strings.Contains(r[3]["error"].(map[string]any)["message"].(string), "unknown tool: nope") {
		t.Errorf("unknown tool = %v", r[3])
	}
}

func TestServeMCP_ToolsList(t *testing.T) {
	c := homeConfig(t)
	r := mcpCall(t, c, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	var names []string
	for _, x := range r[0]["result"].(map[string]any)["tools"].([]any) {
		tool := x.(map[string]any)
		names = append(names, tool["name"].(string))
		schema := tool["inputSchema"].(map[string]any)
		if schema["type"] != "object" {
			t.Errorf("%v schema = %v", tool["name"], schema)
		}
		if tool["name"] == "read_session" {
			if req := schema["required"].([]any); len(req) != 1 || req[0] != "key" {
				t.Errorf("read_session required = %v", req)
			}
			props := schema["properties"].(map[string]any)
			for name, typ := range map[string]string{"query": "string", "match": "integer"} {
				if p, _ := props[name].(map[string]any); p["type"] != typ {
					t.Errorf("read_session %s = %v, want type %s", name, props[name], typ)
				}
			}
		}
	}
	if strings.Join(names, ",") != "search_sessions,list_sessions,read_session" {
		t.Errorf("names = %v", names)
	}
}

func TestServeMCP_IndexAppearsLater(t *testing.T) {
	c := homeConfig(t)
	pr, pw := io.Pipe()
	outR, outW := io.Pipe()
	done := make(chan error, 1)
	t.Cleanup(func() { pw.Close() })
	go func() { done <- serveMCP(c, pr, outW); outW.Close() }()
	dec := json.NewDecoder(outR)
	ask := func() (string, bool) {
		if _, err := io.WriteString(pw, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"search_sessions","arguments":{"query":"hi"}}}`+"\n"); err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := dec.Decode(&m); err != nil {
			t.Fatal(err)
		}
		return resultText(t, m)
	}
	text, isErr := ask()
	if !isErr || !strings.Contains(text, "seance sync") {
		t.Errorf("before sync = %q, %v", text, isErr)
	}
	if _, err := os.Stat(filepath.Join(c.DataDir, "state.db")); err == nil {
		t.Error("state.db was created by the server")
	}
	writeClaudeSession(t, c, cliUUID, "hi")
	if code, _, stderr := capture(t, func() int { return runSync(nil) }); code != 0 {
		t.Fatalf("sync = %d: %s", code, stderr)
	}
	text, isErr = ask()
	if isErr || !strings.Contains(text, cliUUID) {
		t.Errorf("after sync = %q, %v", text, isErr)
	}
	pw.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestSearchAndList(t *testing.T) {
	c, _, _, subID := cliSession(t)
	text, isErr := toolCall(t, c, "search_sessions", `{"query":"hi"}`)
	if isErr || !strings.Contains(text, cliUUID) || !strings.Contains(text, "\n    ") {
		t.Errorf("search = %q, %v", text, isErr)
	}
	text, isErr = toolCall(t, c, "list_sessions", `{}`)
	if isErr || !strings.Contains(text, cliUUID) || strings.Contains(text, subID) {
		t.Errorf("list = %q, %v", text, isErr)
	}
	id2 := "22222222-2222-4222-8222-222222222222"
	writeClaudeSession(t, c, id2, "second")
	if code, _, stderr := capture(t, func() int { return runSync(nil) }); code != 0 {
		t.Fatalf("sync = %d: %s", code, stderr)
	}
	text, _ = toolCall(t, c, "list_sessions", `{"limit":1}`)
	if !strings.HasSuffix(text, "1 more not shown") {
		t.Errorf("limited list = %q", text)
	}
	text, isErr = toolCall(t, c, "list_sessions", `{"harness":"codex"}`)
	if isErr || text != "no sessions" {
		t.Errorf("codex list = %q, %v", text, isErr)
	}
	text, isErr = toolCall(t, c, "search_sessions", `{"query":"zzzznomatch"}`)
	if isErr || text != "no sessions match" {
		t.Errorf("no hits = %q, %v", text, isErr)
	}
	for _, args := range []string{`{"query":""}`, `{}`, `{"query":5}`, `{"query":"hi","limit":"x"}`} {
		if text, isErr := toolCall(t, c, "search_sessions", args); !isErr {
			t.Errorf("args %s = %q, want isError", args, text)
		}
	}
}

func TestReadSession_Pages(t *testing.T) {
	c, _, _, _ := cliSession(t)
	db, err := index.OpenReadOnly(filepath.Join(c.DataDir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	s, err := db.Resolve(cliUUID)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	var want strings.Builder
	if err := index.WriteTranscript(c, s, &want); err != nil {
		t.Fatal(err)
	}
	text, isErr := toolCall(t, c, "read_session", `{"key":"`+cliUUID[:8]+`"}`)
	if isErr || text != want.String() {
		t.Errorf("full read = %q, %v; want %q", text, isErr, want.String())
	}
	text, isErr = toolCall(t, c, "read_session", `{"key":"`+cliUUID[:8]+`","max_chars":5}`)
	total := len([]rune(want.String()))
	hdr := "-- characters 0-5 of " + itoa(total) + "; next: read_session offset=5 --\n"
	more := "\n-- more: call read_session with offset=5 (" + itoa(total) + " characters in all) --"
	if isErr || text != hdr+string([]rune(want.String())[:5])+more {
		t.Errorf("paged read = %q, %v", text, isErr)
	}
	text, isErr = toolCall(t, c, "read_session", `{"key":"`+cliUUID[:8]+`","offset":`+itoa(total+1)+`}`)
	if !isErr || !strings.Contains(text, "past the end") {
		t.Errorf("past end = %q, %v", text, isErr)
	}
	text, isErr = toolCall(t, c, "read_session", `{"key":"`+cliUUID[:8]+`","offset":`+itoa(total)+`}`)
	if isErr || text != "" {
		t.Errorf("at end = %q, %v", text, isErr)
	}
	text, isErr = toolCall(t, c, "read_session", `{"key":"`+cliUUID[:8]+`","offset":-1}`)
	if !isErr {
		t.Errorf("negative offset = %q", text)
	}
	text, isErr = toolCall(t, c, "read_session", `{"key":"99999999"}`)
	if !isErr || !strings.Contains(text, "no session matches") {
		t.Errorf("unknown key = %q, %v", text, isErr)
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func TestReadSession_PagesMultibyte(t *testing.T) {
	c := homeConfig(t)
	writeClaudeSession(t, c, cliUUID, "안녕하세요 세계 🙂 끝")
	if code, _, stderr := capture(t, func() int { return runSync(nil) }); code != 0 {
		t.Fatalf("sync = %d: %s", code, stderr)
	}
	full, isErr := toolCall(t, c, "read_session", `{"key":"`+cliUUID+`"}`)
	if isErr || !strings.Contains(full, "🙂") {
		t.Fatalf("full = %q, %v", full, isErr)
	}
	var got strings.Builder
	for off := 0; ; {
		text, isErr := toolCall(t, c, "read_session", `{"key":"`+cliUUID+`","max_chars":3,"offset":`+itoa(off)+`}`)
		if isErr || !utf8.ValidString(text) {
			t.Fatalf("page at %d = %q, %v", off, text, isErr)
		}
		page, _, cut := strings.Cut(text, "\n-- more: ")
		if cut {
			_, page, _ = strings.Cut(page, " --\n")
		}
		got.WriteString(page)
		if !cut {
			break
		}
		off += 3
	}
	if got.String() != full {
		t.Errorf("pages = %q, want %q", got.String(), full)
	}
}

func TestServeMCP_PanicBecomesError(t *testing.T) {
	old := mcpCallTool
	t.Cleanup(func() { mcpCallTool = old })
	mcpCallTool = func(source.Config, string, json.RawMessage) (mcpToolResult, *mcpError) { panic("boom") }
	r := mcpCall(t, homeConfig(t),
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"x"}}`,
		`{"jsonrpc":"2.0","id":2,"method":"ping"}`)
	e, _ := r[0]["error"].(map[string]any)
	if len(r) != 2 || e["code"] != float64(-32603) || e["message"] != "internal error: boom" {
		t.Errorf("replies = %v", r)
	}
}

func TestRunMCP_Args(t *testing.T) {
	if code := runMCP([]string{"x"}); code != 2 {
		t.Errorf("runMCP(x) = %d, want 2", code)
	}
}

func TestClampLimit(t *testing.T) {
	i := func(n int) *int { return &n }
	for _, c := range []struct {
		in       *int
		def, max int
		want     int
	}{{nil, 10, 50, 10}, {i(0), 10, 50, 10}, {i(-3), 10, 50, 10}, {i(7), 10, 50, 7}, {i(50), 10, 50, 50}, {i(51), 10, 50, 50}} {
		if got := clampLimit(c.in, c.def, c.max); got != c.want {
			t.Errorf("clampLimit(%v, %d, %d) = %d, want %d", c.in, c.def, c.max, got, c.want)
		}
	}
}

func TestMCP_NonPositiveLimitUsesDefault(t *testing.T) {
	c, _, _, _ := cliSession(t)
	for _, tc := range []struct{ tool, args string }{
		{"search_sessions", `{"query":"hi","limit":0}`},
		{"search_sessions", `{"query":"hi","limit":-1}`},
		{"list_sessions", `{"limit":0}`},
		{"list_sessions", `{"limit":-1}`},
		{"read_session", `{"key":"` + cliUUID + `","max_chars":0}`},
		{"read_session", `{"key":"` + cliUUID + `","max_chars":-1}`},
		{"read_session", `{"key":"` + cliUUID + `","max_chars":1000000}`},
	} {
		text, isErr := toolCall(t, c, tc.tool, tc.args)
		if isErr || !strings.Contains(text, "hi") {
			t.Errorf("%s %s = %q, %v", tc.tool, tc.args, text, isErr)
		}
	}
}

func TestReadSession_AmbiguousKey(t *testing.T) {
	c := homeConfig(t)
	a, b := "33333333-aaaa-4aaa-8aaa-aaaaaaaaaaaa", "33333333-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	writeClaudeSession(t, c, a, "one")
	writeClaudeSession(t, c, b, "two")
	if code, _, stderr := capture(t, func() int { return runSync(nil) }); code != 0 {
		t.Fatalf("sync = %d: %s", code, stderr)
	}
	text, isErr := toolCall(t, c, "read_session", `{"key":"33333333"}`)
	if !isErr || !strings.Contains(text, "ambiguous key, candidates:") || !strings.Contains(text, a) || !strings.Contains(text, b) {
		t.Errorf("ambiguous = %q, %v", text, isErr)
	}
}

func TestFindMatches(t *testing.T) {
	for _, tc := range []struct {
		text, q string
		want    []int
	}{
		{"aaaa", "aa", []int{0, 2}},
		{"Foo foo FOO", "foo", []int{0, 4, 8}},
		{"İİ ab", "AB", []int{3}},
		{"abc", "zz", nil},
	} {
		got := findMatches([]rune(tc.text), tc.q)
		if len(got) != len(tc.want) {
			t.Errorf("findMatches(%q, %q) = %v, want %v", tc.text, tc.q, got, tc.want)
			continue
		}
		for i := range got {
			if got[i] != tc.want[i] {
				t.Errorf("findMatches(%q, %q) = %v, want %v", tc.text, tc.q, got, tc.want)
			}
		}
	}
}

// querySession syncs one session and returns its full transcript.
func querySession(t *testing.T, text string) (c source.Config, full string) {
	t.Helper()
	c = homeConfig(t)
	writeClaudeSession(t, c, cliUUID, text)
	if code, _, stderr := capture(t, func() int { return runSync(nil) }); code != 0 {
		t.Fatalf("sync = %d: %s", code, stderr)
	}
	full, isErr := toolCall(t, c, "read_session", `{"key":"`+cliUUID+`"}`)
	if isErr {
		t.Fatalf("full = %q", full)
	}
	return c, full
}

func runePos(full, sub string) int {
	return utf8.RuneCountInString(full[:strings.Index(full, sub)])
}

func TestReadSession_QueryMatches(t *testing.T) {
	c, full := querySession(t, "alpha "+strings.Repeat("x", 100)+" needle one "+strings.Repeat("y", 100)+" NEEDLE two")
	total := utf8.RuneCountInString(full)
	read := func(args string) (string, bool) {
		return toolCall(t, c, "read_session", `{"key":"`+cliUUID+`",`+args+`}`)
	}
	p1 := runePos(full, "needle")
	text, isErr := read(`"query":"needle","max_chars":40`)
	first, _, _ := strings.Cut(text, "\n")
	wantFirst := `-- match 1 of 2 for "needle" at character ` + itoa(p1) + `; characters ` + itoa(p1-10) + `-` + itoa(p1+30) + ` of ` + itoa(total) + `; next match: read_session query="needle" match=2 --`
	if isErr || first != wantFirst || !strings.Contains(text, "needle one") {
		t.Errorf("match 1 = %q, %v; want first line %q", text, isErr, wantFirst)
	}
	if !strings.Contains(text, "\n-- more: call read_session with offset="+itoa(p1+30)+" (") {
		t.Errorf("match 1 lacks more line: %q", text)
	}
	text, isErr = read(`"query":"needle","match":2,"max_chars":40`)
	first, _, _ = strings.Cut(text, "\n")
	if isErr || !strings.HasPrefix(first, `-- match 2 of 2 for`) || strings.Contains(first, "next match") ||
		!strings.Contains(text, "NEEDLE two") || strings.Contains(text, "-- more:") {
		t.Errorf("match 2 = %q, %v", text, isErr)
	}
	if text, isErr = read(`"query":"needle","match":3,"max_chars":40`); !isErr || !strings.Contains(text, `only 2 matches for "needle"`) {
		t.Errorf("match 3 = %q, %v", text, isErr)
	}
	if text, isErr = read(`"query":"alpha","max_chars":200`); isErr || !strings.Contains(text, "characters 0-200 of") {
		t.Errorf("alpha = %q, %v", text, isErr)
	}
	want := `"zzz" does not appear in this session (` + itoa(total) + ` characters)`
	if text, isErr = read(`"query":"zzz"`); !isErr || !strings.Contains(text, want) {
		t.Errorf("zzz = %q, %v; want %q", text, isErr, want)
	}
}

func TestReadSession_QueryMultibyte(t *testing.T) {
	c, full := querySession(t, "안녕하세요 İstanbul 회의에서 재시도는 세 번으로 정했다")
	text, isErr := toolCall(t, c, "read_session", `{"key":"`+cliUUID+`","query":"재시도","max_chars":8}`)
	if isErr || !utf8.ValidString(text) || !strings.Contains(text, "재시도") ||
		!strings.Contains(text, "at character "+itoa(runePos(full, "재시도"))+";") {
		t.Errorf("text = %q, %v", text, isErr)
	}
}

func TestReadSession_QueryArgs(t *testing.T) {
	c, full := querySession(t, "alpha needle beta")
	read := func(args string) (string, bool) {
		return toolCall(t, c, "read_session", `{"key":"`+cliUUID+`",`+args+`}`)
	}
	if text, isErr := read(`"query":"needle","offset":5`); !isErr || !strings.Contains(text, "pass offset or query, not both") {
		t.Errorf("offset+query = %q, %v", text, isErr)
	}
	if text, isErr := read(`"query":"needle","offset":0,"match":0`); isErr || !strings.Contains(text, "match 1 of") {
		t.Errorf("defaults = %q, %v", text, isErr)
	}
	for _, args := range []string{`"query":"   "`, `"match":2`} {
		if text, isErr := read(args); isErr || text != full {
			t.Errorf("%s = %q, %v; want %q", args, text, isErr, full)
		}
	}
}

func TestReadSession_QuerySubagent(t *testing.T) {
	c := homeConfig(t)
	writeClaudeSession(t, c, cliUUID, "parent only")
	sub := filepath.Join(c.ClaudeRoot, cliProj, cliUUID, "subagents", "agent-a1b2c3d4.jsonl")
	if err := os.MkdirAll(filepath.Dir(sub), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sub, []byte(claudeLine(cliUUID, "the zebra clue")), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, _, stderr := capture(t, func() int { return runSync(nil) }); code != 0 {
		t.Fatalf("sync = %d: %s", code, stderr)
	}
	db, err := index.Open(filepath.Join(c.DataDir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	kids, err := db.Children("claude:" + cliUUID)
	db.Close()
	if err != nil || len(kids) != 1 {
		t.Fatalf("children = %v, %v", kids, err)
	}
	id := kids[0].NativeID
	text, isErr := toolCall(t, c, "read_session", `{"key":"`+cliUUID+`","query":"zebra"}`)
	want := `"zebra" does not appear in this session but appears in its subagent session ` + id + `; read it with read_session key=` + id + ` query="zebra"`
	if !isErr || !strings.Contains(text, want) {
		t.Errorf("parent = %q, %v; want %q", text, isErr, want)
	}
	text, isErr = toolCall(t, c, "read_session", `{"key":"`+id+`","query":"zebra"}`)
	if isErr || !strings.Contains(text, "match 1 of") {
		t.Errorf("subagent = %q, %v", text, isErr)
	}
	if text, isErr = toolCall(t, c, "read_session", `{"key":"`+cliUUID+`","query":"nowhere"}`); !isErr || strings.Contains(text, "subagent") {
		t.Errorf("none = %q, %v", text, isErr)
	}
}
