package index

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ksj000625/seance/internal/source"
)

const (
	uuid3 = "33333333-3333-4333-8333-333333333333"
	// Shares its first 8 characters with uuid1's family below.
	uuidA = "abcdef01-0000-4000-8000-000000000001"
	uuidB = "abcdef01-0000-4000-8000-000000000002"
)

// claudeAt builds a one-message Claude session with a chosen timestamp and cwd.
func claudeAt(id, cwd, ts, text string) string {
	return `{"type":"user","sessionId":"` + id + `","cwd":"` + cwd + `","timestamp":"` + ts + `","message":{"role":"user","content":"` + text + `"}}` + "\n"
}

// fixture: uuid1 (/Users/me/app, newest, has a subagent), uuid2 (/Users/me/other, older, source deleted), uuid3 (/Users/me/app, oldest).
func fixture(t *testing.T) (source.Config, *DB) {
	t.Helper()
	c, db := setup(t)
	putBackup(t, c, source.Claude, proj+"/"+uuid1+".jsonl", claudeAt(uuid1, "/Users/me/app", "2026-03-01T00:00:00Z", "오프셋 처리 방식을 바꾸자"))
	putBackup(t, c, source.Claude, proj+"/"+uuid1+"/subagents/agent-aaaaaaaa.jsonl", claudeAt(uuid1, "/Users/me/app", "2026-03-01T00:01:00Z", "subagentonly zebra 오프셋"))
	putBackup(t, c, source.Claude, proj+"/"+uuid2+".jsonl", claudeAt(uuid2, "/Users/me/other", "2026-02-01T00:00:00Z", "백업 확인 100% done a_b"))
	putBackup(t, c, source.Claude, proj+"/"+uuid3+".jsonl", claudeAt(uuid3, "/Users/me/app", "2026-01-01T00:00:00Z", "plain english words"))
	putSource(t, c, source.Claude, proj+"/"+uuid1+".jsonl")
	putSource(t, c, source.Claude, proj+"/"+uuid3+".jsonl")
	update(t, c, db)
	return c, db
}

func TestList_DefaultsExcludeSubagents(t *testing.T) {
	_, db := fixture(t)
	got, err := db.List(ListFilter{})
	if err != nil || len(got) != 3 {
		t.Fatalf("got %d, err %v", len(got), err)
	}
	if got[0].NativeID != uuid1 || got[2].NativeID != uuid3 {
		t.Errorf("order = %s ... %s", got[0].NativeID, got[2].NativeID)
	}
	all, _ := db.List(ListFilter{IncludeSub: true})
	if len(all) != 4 {
		t.Errorf("with subagents = %d", len(all))
	}
}

func TestList_DeletedOnly(t *testing.T) {
	_, db := fixture(t)
	got, err := db.List(ListFilter{DeletedOnly: true})
	if err != nil || len(got) != 1 || got[0].NativeID != uuid2 {
		t.Errorf("got %+v, err %v", got, err)
	}
}

func TestList_Project(t *testing.T) {
	_, db := fixture(t)
	got, err := db.List(ListFilter{Project: "/Users/me/app"})
	if err != nil || len(got) != 2 {
		t.Fatalf("got %d, err %v", len(got), err)
	}
	for _, s := range got {
		if s.CWD != "/Users/me/app" {
			t.Errorf("cwd = %q", s.CWD)
		}
	}
	if got, _ := db.List(ListFilter{Harness: "codex"}); len(got) != 0 {
		t.Errorf("codex = %d", len(got))
	}
}

func TestSearch_Korean(t *testing.T) {
	_, db := fixture(t)
	hits, err := db.Search("오프셋 처리", 10)
	if err != nil || len(hits) != 1 || hits[0].Session.NativeID != uuid1 {
		t.Fatalf("hits %+v, err %v", hits, err)
	}
	if !strings.Contains(hits[0].Snippet, "오프셋") {
		t.Errorf("snippet = %q", hits[0].Snippet)
	}
}

func TestSearch_TwoRuneKorean(t *testing.T) {
	_, db := fixture(t)
	hits, err := db.Search("백업", 10)
	if err != nil || len(hits) != 1 || hits[0].Session.NativeID != uuid2 {
		t.Fatalf("hits %+v, err %v", hits, err)
	}
	if !strings.Contains(hits[0].Snippet, "[백업]") {
		t.Errorf("snippet = %q", hits[0].Snippet)
	}
}

func TestSearch_LikeWildcardsAreLiteral(t *testing.T) {
	_, db := fixture(t)
	for q, want := range map[string]int{"%": 1, "_": 1, "e_": 0, "0%": 1, "%d": 0, `\`: 0} {
		hits, err := db.Search(q, 10)
		if err != nil || len(hits) != want {
			t.Errorf("%q: %d hits (want %d), err %v", q, len(hits), want, err)
		}
	}
}

func TestSearch_SpecialChars(t *testing.T) {
	_, db := fixture(t)
	for _, q := range []string{`"`, `a*`, `-x`, `foo:bar`, `AND`, `(`, `"quoted" OR (x`, `NEAR(a b)`, `ab"cd`, `foo"`, `"foo`} {
		if _, err := db.Search(q, 10); err != nil {
			t.Errorf("%q: %v", q, err)
		}
	}
}

func TestSearch_SubagentHitShowsParent(t *testing.T) {
	_, db := fixture(t)
	hits, err := db.Search("zebra", 10)
	if err != nil || len(hits) != 1 || hits[0].Session.Key != "claude:"+uuid1 {
		t.Fatalf("hits %+v, err %v", hits, err)
	}
}

func TestSearch_OneHitPerSessionAndLimit(t *testing.T) {
	_, db := fixture(t)
	// "오프셋" is in the parent and in the subagent: still one hit.
	hits, err := db.Search("오프셋", 10)
	if err != nil || len(hits) != 1 {
		t.Fatalf("hits %d, err %v", len(hits), err)
	}
	for _, q := range []string{"e", "o"} { // LIKE path; two sessions match, limit applies after grouping
		if all, _ := db.Search(q, 10); len(all) < 2 {
			t.Fatalf("%q: fixture should match two sessions, got %d", q, len(all))
		}
		if hits, _ := db.Search(q, 1); len(hits) != 1 {
			t.Errorf("%q: limit 1 gave %d hits", q, len(hits))
		}
	}
	if hits, _ := db.Search("words", 1); len(hits) != 1 {
		t.Errorf("fts limit 1 gave %d hits", len(hits))
	}
}

func TestShow_GzBackup(t *testing.T) {
	c, db := setup(t)
	putBackup(t, c, source.Claude, proj+"/"+uuid1+".jsonl.gz", gz(claudeJSONL(uuid1, "compressed words")))
	update(t, c, db)
	s, err := db.Session("claude:" + uuid1)
	if err != nil {
		t.Fatal(err)
	}
	var b bytes.Buffer
	if err := WriteTranscript(c, s, &b); err != nil {
		t.Fatal(err)
	}
	want := "[user] 2026-01-02T01:00:00Z\ncompressed words\n[assistant] 2026-01-02T01:00:05Z\ndone\n"
	if b.String() != want {
		t.Errorf("got %q", b.String())
	}
}

func TestResolve(t *testing.T) {
	c, db := fixture(t)
	putBackup(t, c, source.Claude, proj+"/"+uuidA+".jsonl", claudeAt(uuidA, "/Users/me/app", "2026-04-01T00:00:00Z", "one"))
	putBackup(t, c, source.Claude, proj+"/"+uuidB+".jsonl", claudeAt(uuidB, "/Users/me/app", "2026-04-02T00:00:00Z", "two"))
	update(t, c, db)

	if s, err := db.Resolve(uuid1[:8]); err != nil || s.NativeID != uuid1 {
		t.Errorf("8 chars: %+v, %v", s, err)
	}
	if _, err := db.Resolve(uuid1[:7]); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("7 chars: %v", err)
	}
	if _, err := db.Resolve("99999999"); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing: %v", err)
	}
	if _, err := db.Resolve("%%%%%%%%"); !errors.Is(err, ErrNotFound) {
		t.Errorf("wildcard prefix: %v", err)
	}
	var amb *AmbiguousError
	if _, err := db.Resolve(uuidA[:8]); !errors.As(err, &amb) || len(amb.Candidates) != 2 {
		t.Errorf("ambiguous: %v", err)
	}
	if s, err := db.Resolve("agent-aa"); err != nil || s.ParentKey != "claude:"+uuid1 {
		t.Errorf("subagent: %+v, %v", s, err)
	}
	if ch, err := db.Children("claude:" + uuid1); err != nil || len(ch) != 1 {
		t.Errorf("children %v, %v", ch, err)
	}
	if fs, err := db.Files("claude:" + uuid1); err != nil || len(fs) != 1 {
		t.Errorf("files %v, %v", fs, err)
	}
}

func TestSearch_NUL(t *testing.T) {
	_, db := fixture(t)
	for q, want := range map[string]int{"x\x00y": 0, "\x00": 0, "\x00\x00": 0, "pl\x00ain": 1, "백\x00업": 1} {
		hits, err := db.Search(q, 10)
		if err != nil || len(hits) != want {
			t.Errorf("%q: %d hits (want %d), err %v", q, len(hits), want, err)
		}
	}
}

func TestSearch_Bm25Order(t *testing.T) {
	c, db := setup(t)
	// The newer session mentions the word once, the older one many times: bm25 puts the older one first.
	putBackup(t, c, source.Claude, proj+"/"+uuid1+".jsonl", claudeAt(uuid1, "/Users/me/app", "2026-03-01T00:00:00Z", "needle in a long haystack of other unrelated filler words here"))
	putBackup(t, c, source.Claude, proj+"/"+uuid2+".jsonl", claudeAt(uuid2, "/Users/me/app", "2026-01-01T00:00:00Z", "needle needle needle needle"))
	update(t, c, db)
	hits, err := db.Search("needle", 10)
	if err != nil || len(hits) != 2 || hits[0].Session.NativeID != uuid2 {
		t.Fatalf("hits %+v, err %v", hits, err)
	}
}

func TestResolve_ExactBeatsLongerCandidate(t *testing.T) {
	c, db := setup(t)
	short, long := "abcdef01", "abcdef01-extra"
	putBackup(t, c, source.Claude, proj+"/"+short+".jsonl", claudeAt(short, "/Users/me/app", "2026-04-01T00:00:00Z", "one"))
	putBackup(t, c, source.Claude, proj+"/"+long+".jsonl", claudeAt(long, "/Users/me/app", "2026-04-02T00:00:00Z", "two"))
	update(t, c, db)
	if s, err := db.Resolve(short); err != nil || s.NativeID != short {
		t.Errorf("got %+v, err %v", s, err)
	}
}

func TestOpenReadOnly(t *testing.T) {
	c, db := setup(t)
	putBackup(t, c, source.Claude, proj+"/"+uuid1+".jsonl", claudeJSONL(uuid1, "hi"))
	update(t, c, db)
	db.Close() // the last connection closes: SQLite checkpoints and removes -wal/-shm
	path := filepath.Join(c.DataDir, "state.db")
	ro, err := OpenReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	if n := count(t, ro, `SELECT count(*) FROM sessions`); n != 1 {
		t.Errorf("sessions = %d", n)
	}
	if _, err := ro.Exec(`DELETE FROM sessions`); err == nil {
		t.Error("write succeeded on a read-only handle")
	}
	if _, err := OpenReadOnly(filepath.Join(c.DataDir, "missing.db")); err == nil {
		t.Error("missing file: want error")
	}
	if _, err := os.Stat(filepath.Join(c.DataDir, "missing.db")); !os.IsNotExist(err) {
		t.Errorf("OpenReadOnly created the file: %v", err)
	}
}
