package parse

import (
	"database/sql"
	"errors"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

func TestCodex_Basic(t *testing.T) {
	f, err := os.Open("testdata/codex_basic.jsonl")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	s, err := Codex(f)
	if err != nil {
		t.Fatal(err)
	}
	if s.NativeID != "T1" || s.ParentID != "" || s.CWD != "/Users/me/app" || s.HistoryMode != "paginated" {
		t.Errorf("meta = %+v", s)
	}
	if s.Title != "로그인 버그 고쳐줘" {
		t.Errorf("Title = %q", s.Title)
	}
	if s.StartedAt != "2026-01-02T01:00:00Z" || s.LastActivity != "2026-01-02T01:00:05Z" {
		t.Errorf("times = %q, %q", s.StartedAt, s.LastActivity)
	}
	if len(s.Messages) != 2 || s.Messages[0].Text != "로그인 버그 고쳐줘" || s.Messages[0].Time != "2026-01-02T01:00:03Z" || s.Messages[1].Text != "수정했습니다" {
		t.Errorf("Messages = %+v", s.Messages)
	}
	if s.ResponseItems != 2 || s.BadLines != 0 {
		t.Errorf("ResponseItems=%d BadLines=%d", s.ResponseItems, s.BadLines)
	}
}

func TestCodex_Subagent(t *testing.T) {
	s, err := Codex(strings.NewReader(`{"type":"session_meta","payload":{"id":"T2","parent_thread_id":"T1"}}` + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	if s.NativeID != "T2" || s.ParentID != "T1" {
		t.Errorf("ids = %q, %q", s.NativeID, s.ParentID)
	}
}

func TestCodex_OnlyMachineBlocks(t *testing.T) {
	in := `{"timestamp":"2026-01-02T01:00:00Z","type":"session_meta","payload":{"id":"T3","timestamp":"2026-01-02T01:00:00Z"}}` + "\n" +
		`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<user_instructions>\nbe nice\n</user_instructions>"},7,{"type":"input_text","text":"<environment_context>x</environment_context>"}]}}` + "\n" +
		`{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"<command-name>/review</command-name>\n<command-message>review</command-message>\n<command-args></command-args>"}]}}` + "\n"
	s, err := Codex(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Messages) != 0 || s.Title != FallbackTitle("2026-01-02T01:00:00Z") || s.BadLines != 0 {
		t.Errorf("got %+v", s)
	}
}

func TestCodex_MalformedElementKeepsText(t *testing.T) {
	in := `{"type":"response_item","payload":{"type":"message","role":"assistant","content":[7,{"type":"output_text","text":"ok"}]}}` + "\n"
	s, _ := Codex(strings.NewReader(in))
	if len(s.Messages) != 1 || s.Messages[0].Text != "ok" {
		t.Errorf("Messages = %+v", s.Messages)
	}
}

func mkDB(t *testing.T, path string, stmts ...string) {
	t.Helper()
	// URI form: a plain name loses everything after a '?' in the path.
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: path}).String())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			t.Fatal(err)
		}
	}
}

const threadsDDL = `CREATE TABLE threads (id TEXT, title TEXT, first_user_message TEXT, cwd TEXT, rollout_path TEXT)`

func TestCodex_FirstMetaWins(t *testing.T) {
	in := `{"type":"session_meta","payload":{"id":"P","cwd":"/Users/me/app","timestamp":"2026-01-02T01:00:00Z"}}` + "\n" +
		`{"type":"session_meta","payload":{"id":"C"}}` + "\n"
	s, err := Codex(strings.NewReader(in))
	if err != nil {
		t.Fatal(err)
	}
	if s.NativeID != "P" || s.CWD != "/Users/me/app" || s.StartedAt != "2026-01-02T01:00:00Z" {
		t.Errorf("got %+v", s)
	}
}

func TestCodexThreads(t *testing.T) {
	dir := t.TempDir()
	mkDB(t, filepath.Join(dir, "state_4.sqlite"), threadsDDL, `INSERT INTO threads VALUES ('A','a','','/Users/me/a','/r/a')`)
	mkDB(t, filepath.Join(dir, "state_5.sqlite"), threadsDDL, `INSERT INTO threads VALUES ('B','b',NULL,'/Users/me/b','/r/b')`)
	got, err := CodexThreads(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got["B"] != (Thread{ID: "B", Title: "b", CWD: "/Users/me/b", RolloutPath: "/r/b"}) {
		t.Errorf("got %+v", got)
	}

	// Numeric, not lexical: state_10 beats state_9.
	dir = t.TempDir()
	mkDB(t, filepath.Join(dir, "state_9.sqlite"), threadsDDL, `INSERT INTO threads VALUES ('N9','','','','')`)
	mkDB(t, filepath.Join(dir, "state_10.sqlite"), threadsDDL, `INSERT INTO threads VALUES ('N10','','','','')`)
	if got, _ := CodexThreads(dir); len(got) != 1 || got["N10"].ID != "N10" {
		t.Errorf("numeric order: %+v", got)
	}

	got, err = CodexThreads(t.TempDir())
	if err != nil || len(got) != 0 {
		t.Errorf("empty dir: %v, %v", got, err)
	}
	// Path characters that are special in URIs or globs must not truncate the path or drop mode=ro.
	for _, name := range []string{"a b", "q?x", "h#x", "p%41x", "br[1]"} {
		dir := filepath.Join(t.TempDir(), name)
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		mkDB(t, filepath.Join(dir, "state_1.sqlite"), threadsDDL, `INSERT INTO threads VALUES ('S','','','','')`)
		if got, _ := CodexThreads(dir); got["S"].ID != "S" {
			t.Errorf("dir %q: %+v", name, got)
		}
	}
	// Schema without the expected table: empty result and an error, so callers can say the DB is unreadable.
	dir = t.TempDir()
	mkDB(t, filepath.Join(dir, "state_1.sqlite"), `CREATE TABLE other (x)`)
	if got, err := CodexThreads(dir); err == nil || len(got) != 0 {
		t.Errorf("bad schema: %v, %v", got, err)
	}
}

func TestCodexHistoryItems(t *testing.T) {
	dir := t.TempDir()
	mkDB(t, filepath.Join(dir, "thread_history_1.sqlite"), `CREATE TABLE thread_items (thread_id TEXT, item_id TEXT)`,
		`INSERT INTO thread_items VALUES ('T1','a'),('T1','b'),('T1','c'),('T2','d')`)
	got, err := CodexHistoryItems(dir)
	if err != nil || got["T1"] != 3 || got["T2"] != 1 {
		t.Errorf("got %v, %v", got, err)
	}
	if got, err := CodexHistoryItems(t.TempDir()); !errors.Is(err, ErrNoCodexDB) || len(got) != 0 {
		t.Errorf("no DB: %v, %v", got, err)
	}
	dir = t.TempDir()
	mkDB(t, filepath.Join(dir, "thread_history_1.sqlite"), `CREATE TABLE other (x)`)
	if got, err := CodexHistoryItems(dir); err == nil || len(got) != 0 {
		t.Errorf("bad schema: %v, %v", got, err)
	}
}

// snapshot maps every file in dir to its bytes.
func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		out[e.Name()] = string(b)
	}
	return out
}

// Reading Codex DBs must not write under the Codex root, not even SQLite's -wal/-shm sidecars (#48).
func TestCodexDBs_ReadWithoutWriting(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Cleanup(func() {
		if left, _ := os.ReadDir(tmp); len(left) != 0 {
			t.Errorf("temp copies left behind: %v", left)
		}
	})
	t.Run("closed WAL database", func(t *testing.T) {
		dir := t.TempDir()
		mkDB(t, filepath.Join(dir, "state_1.sqlite"), `PRAGMA journal_mode=WAL`, threadsDDL, `INSERT INTO threads VALUES ('S','','','','')`)
		mkDB(t, filepath.Join(dir, "thread_history_1.sqlite"), `PRAGMA journal_mode=WAL`,
			`CREATE TABLE thread_items (thread_id TEXT, item_id TEXT)`, `INSERT INTO thread_items VALUES ('S','a')`)
		before := snapshot(t, dir)
		if len(before) != 2 {
			t.Fatalf("fixture has sidecars: %v", before)
		}
		if got, err := CodexThreads(dir); err != nil || got["S"].ID != "S" {
			t.Errorf("threads: %v, %v", got, err)
		}
		if got, err := CodexHistoryItems(dir); err != nil || got["S"] != 1 {
			t.Errorf("items: %v, %v", got, err)
		}
		if after := snapshot(t, dir); !maps.Equal(before, after) {
			t.Errorf("codex root changed: %d files before, %d after", len(before), len(after))
		}
	})
	t.Run("writer still open", func(t *testing.T) {
		dir := t.TempDir()
		w, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: filepath.Join(dir, "state_1.sqlite")}).String())
		if err != nil {
			t.Fatal(err)
		}
		defer w.Close()
		w.SetMaxOpenConns(1)
		// No checkpoint, so the row lives only in the -wal file, as while Codex runs.
		for _, s := range []string{`PRAGMA journal_mode=WAL`, `PRAGMA wal_autocheckpoint=0`, threadsDDL, `INSERT INTO threads VALUES ('W','','','','')`} {
			if _, err := w.Exec(s); err != nil {
				t.Fatal(err)
			}
		}
		before := snapshot(t, dir)
		if got, err := CodexThreads(dir); err != nil || got["W"].ID != "W" {
			t.Errorf("threads: %v, %v", got, err)
		}
		if after := snapshot(t, dir); !maps.Equal(before, after) {
			t.Errorf("codex root changed while Codex holds the DB")
		}
	})
}
