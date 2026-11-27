package parse

import (
	"os"
	"strings"
	"testing"
	"time"
)

func mustParse(t *testing.T, name string) Session {
	t.Helper()
	f, err := os.Open("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	s, err := Claude(f)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestClaude_Basic(t *testing.T) {
	s := mustParse(t, "claude_basic.jsonl")
	if s.NativeID != "sess-1" {
		t.Errorf("NativeID = %q", s.NativeID)
	}
	if s.CWD != "/Users/me/work/tool/call" {
		t.Errorf("CWD = %q", s.CWD)
	}
	if s.Title != "백업 엔진 오프셋 처리 설계해줘" {
		t.Errorf("Title = %q", s.Title)
	}
	if s.StartedAt != "2026-01-02T01:00:00Z" || s.LastActivity != "2026-01-02T01:03:00Z" {
		t.Errorf("times = %q, %q", s.StartedAt, s.LastActivity)
	}
	if len(s.Messages) != 2 || s.Messages[0].Role != "user" || s.Messages[0].Text != "백업 엔진 오프셋 처리 설계해줘" || s.Messages[0].Time != "2026-01-02T01:02:03Z" || s.Messages[1].Text != "좋습니다" {
		t.Errorf("Messages = %+v", s.Messages)
	}
	if s.BadLines != 1 {
		t.Errorf("BadLines = %d", s.BadLines)
	}
}

func TestClaude_HugeAndBrokenLines(t *testing.T) {
	in := `{"type":"user","message":{"role":"user","content":"` + strings.Repeat("A", 5<<20) + `"}}` + "\n" +
		"\xff\xfe garbage\n" + "not json\n" +
		`{"type":"assistant","message":{"role":"assistant","content":"still here"}}` + "\n"
	s, err := Claude(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	if s.BadLines != 2 {
		t.Errorf("BadLines = %d", s.BadLines)
	}
	if n := len(s.Messages); n != 2 || len(s.Messages[0].Text) != 5<<20 || s.Messages[1].Text != "still here" {
		t.Errorf("Messages = %d", n)
	}
}

func TestClaude_MalformedBlockKeepsText(t *testing.T) {
	in := `{"type":"assistant","message":{"content":[null,5,{"type":"text","text":"kept"}]}}` + "\n" +
		`{"type":"user","message":{"content":"no trailing newline"}}`
	s, err := Claude(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Messages) != 2 || s.Messages[0].Text != "kept" || s.Messages[1].Text != "no trailing newline" {
		t.Errorf("Messages = %+v", s.Messages)
	}
}

func TestTitle(t *testing.T) {
	long := strings.Repeat("가", 61)
	for _, c := range []struct{ in, want string }{
		{long, strings.Repeat("가", 60) + "…"},
		{strings.Repeat("가", 60), strings.Repeat("가", 60)},
		{"  첫줄\n둘째", "첫줄"},
	} {
		if got := Title(c.in); got != c.want {
			t.Errorf("Title(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestFallbackTitle(t *testing.T) {
	// time.Local is read once per process, so TZ via t.Setenv breaks if another test formats local time first.
	loc, err := time.LoadLocation("Asia/Seoul")
	if err != nil {
		t.Fatal(err)
	}
	old := time.Local
	time.Local = loc
	t.Cleanup(func() { time.Local = old })
	if got := FallbackTitle("2026-11-16T05:03:00Z"); got != "Session 2026-11-16 14:03" {
		t.Errorf("got %q", got)
	}
	if got := FallbackTitle("bad"); got != "Session" {
		t.Errorf("got %q", got)
	}
}
