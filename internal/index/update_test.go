package index

import (
	"bytes"
	"compress/gzip"
	"database/sql"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ksj000625/seance/internal/source"
)

const (
	uuid1  = "11111111-1111-4111-8111-111111111111"
	uuid2  = "22222222-2222-4222-8222-222222222222"
	proj   = "-Users-me-app"
	codexA = "sessions/2026/01/02/rollout-2026-01-02T01-00-00-T1.jsonl"
	codexB = "archived_sessions/rollout-2026-01-02T01-00-00-T1.jsonl"
)

// setup returns a temporary Config and an open index in its DataDir.
func setup(t *testing.T) (source.Config, *DB) {
	t.Helper()
	base := t.TempDir()
	c := source.Config{
		ClaudeRoot: filepath.Join(base, "claude", "projects"),
		CodexRoot:  filepath.Join(base, "codex"),
		DataDir:    filepath.Join(base, "data dir"), // the real DataDir has a space
	}
	if err := os.MkdirAll(c.DataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	db, err := Open(filepath.Join(c.DataDir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return c, db
}

func claudeJSONL(id, text string) string {
	return `{"type":"user","sessionId":"` + id + `","cwd":"/Users/me/app","timestamp":"2026-01-02T01:00:00Z","message":{"role":"user","content":"` + text + `"}}` + "\n" +
		`{"type":"assistant","sessionId":"` + id + `","timestamp":"2026-01-02T01:00:05Z","message":{"role":"assistant","content":[{"type":"text","text":"done"}]}}` + "\n"
}

func codexJSONL(id, mode string, items bool) string {
	s := `{"timestamp":"2026-01-02T01:00:00Z","type":"session_meta","payload":{"id":"` + id + `","timestamp":"2026-01-02T01:00:00Z","cwd":"/Users/me/app","history_mode":"` + mode + `"}}` + "\n"
	if items {
		s += `{"timestamp":"2026-01-02T01:00:01Z","type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"parser title text"}]}}` + "\n"
	}
	return s
}

func gz(s string) string {
	var b bytes.Buffer
	w := gzip.NewWriter(&b)
	io.WriteString(w, s)
	w.Close()
	return b.String()
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// putBackup writes a backup file at backups/<h>/<rel>.
func putBackup(t *testing.T, c source.Config, h source.Harness, rel, content string) {
	t.Helper()
	write(t, c.BackupPath(h, rel), content)
}

// putSource writes a source file at <root>/<rel>.
func putSource(t *testing.T, c source.Config, h source.Harness, rel string) {
	t.Helper()
	write(t, filepath.Join(c.Root(h), filepath.FromSlash(rel)), "x")
}

func update(t *testing.T, c source.Config, db *DB) UpdateReport {
	t.Helper()
	r, err := db.Update(c, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func session(t *testing.T, db *DB, key string) SessionRow {
	t.Helper()
	var s SessionRow
	var parent, cwd, started, last, missing sql.NullString
	err := db.QueryRow(`SELECT session_key, harness, native_id, parent_key, title, cwd, started_at, last_activity,
		primary_backup, source_present, source_missing_since FROM sessions WHERE session_key=?`, key).
		Scan(&s.Key, &s.Harness, &s.NativeID, &parent, &s.Title, &cwd, &started, &last, &s.PrimaryBackup, &s.SourcePresent, &missing)
	if err != nil {
		t.Fatalf("session %s: %v", key, err)
	}
	s.ParentKey, s.CWD, s.StartedAt, s.LastActivity, s.MissingSince = parent.String, cwd.String, started.String, last.String, missing.String
	return s
}

func count(t *testing.T, db *DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func mkSQLite(t *testing.T, path string, stmts ...string) {
	t.Helper()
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

func TestUpdate_ClaudeSessionAndSubagent(t *testing.T) {
	c, db := setup(t)
	putBackup(t, c, source.Claude, proj+"/"+uuid1+".jsonl", claudeJSONL(uuid1, "main session"))
	sub := proj + "/" + uuid1 + "/subagents/agent-1.jsonl"
	putBackup(t, c, source.Claude, sub, claudeJSONL(uuid1, "subagent task"))
	wf := proj + "/" + uuid1 + "/subagents/workflows/wf_1/agent-2.jsonl"
	putBackup(t, c, source.Claude, wf, claudeJSONL(uuid1, "workflow agent"))
	r := update(t, c, db)
	if r.Parsed != 3 || r.Failed != 0 {
		t.Errorf("report = %+v", r)
	}
	if n := count(t, db, `SELECT count(*) FROM sessions`); n != 3 {
		t.Fatalf("sessions = %d", n)
	}
	m := session(t, db, "claude:"+uuid1)
	if m.NativeID != uuid1 || m.ParentKey != "" || m.Title != "main session" || m.CWD != "/Users/me/app" {
		t.Errorf("main = %+v", m)
	}
	s := session(t, db, "claude-sub:"+sub)
	if s.ParentKey != "claude:"+uuid1 || s.NativeID != "agent-1" {
		t.Errorf("sub = %+v", s)
	}
	if w := session(t, db, "claude-sub:"+wf); w.ParentKey != "claude:"+uuid1 {
		t.Errorf("workflow sub = %+v", w)
	}
}

func TestUpdate_OnlyChangedReparsed(t *testing.T) {
	c, db := setup(t)
	rel := proj + "/" + uuid1 + ".jsonl"
	putBackup(t, c, source.Claude, rel, claudeJSONL(uuid1, "first"))
	if r := update(t, c, db); r.Parsed != 1 {
		t.Fatalf("first Parsed = %d", r.Parsed)
	}
	if r := update(t, c, db); r.Parsed != 0 {
		t.Errorf("unchanged Parsed = %d", r.Parsed)
	}
	f, err := os.OpenFile(c.BackupPath(source.Claude, rel), os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString(`{"type":"user","sessionId":"` + uuid1 + `","timestamp":"2026-01-03T01:00:00Z","message":{"content":"appended words"}}` + "\n")
	f.Close()
	if r := update(t, c, db); r.Parsed != 1 {
		t.Errorf("appended Parsed = %d", r.Parsed)
	}
	if n := count(t, db, `SELECT count(*) FROM fts`); n != 3 {
		t.Errorf("fts rows = %d, want 3 (old rows replaced)", n)
	}
	if s := session(t, db, "claude:"+uuid1); s.LastActivity != "2026-01-03T01:00:00Z" {
		t.Errorf("LastActivity = %q", s.LastActivity)
	}
}

func TestUpdate_ParseFailureKeepsGoing(t *testing.T) {
	c, db := setup(t)
	broken := proj + "/" + uuid2 + ".jsonl"
	putBackup(t, c, source.Claude, broken, "not json at all\n{{{\n")
	putBackup(t, c, source.Claude, proj+"/"+uuid1+".jsonl", claudeJSONL(uuid1, "valid"))
	r, err := db.Update(c, io.Discard)
	if err != nil || r.Failed != 1 || r.Unreadable != 0 { // a file with no session id is not a read failure
		t.Fatalf("r=%+v err=%v", r, err)
	}
	if n := count(t, db, `SELECT count(*) FROM sessions`); n != 1 {
		t.Errorf("sessions = %d", n)
	}
	var key, perr sql.NullString
	if err := db.QueryRow(`SELECT session_key, parse_error FROM files WHERE backup_path=?`, "claude/"+broken).Scan(&key, &perr); err != nil {
		t.Fatal(err)
	}
	if key.Valid || perr.String != "no session id" {
		t.Errorf("broken file: key=%v parse_error=%q", key, perr.String)
	}
}

func TestUpdate_SourceMissing(t *testing.T) {
	c, db := setup(t)
	rel := proj + "/" + uuid1 + ".jsonl"
	putBackup(t, c, source.Claude, rel, claudeJSONL(uuid1, "hello"))
	putSource(t, c, source.Claude, rel)
	update(t, c, db)
	if s := session(t, db, "claude:"+uuid1); !s.SourcePresent || s.MissingSince != "" {
		t.Fatalf("present: %+v", s)
	}
	if err := os.Remove(filepath.Join(c.ClaudeRoot, rel)); err != nil {
		t.Fatal(err)
	}
	update(t, c, db)
	s := session(t, db, "claude:"+uuid1)
	if s.SourcePresent || s.MissingSince == "" {
		t.Fatalf("missing: %+v", s)
	}
	update(t, c, db)
	if again := session(t, db, "claude:"+uuid1); again.MissingSince != s.MissingSince {
		t.Errorf("MissingSince moved: %q -> %q", s.MissingSince, again.MissingSince)
	}
	putSource(t, c, source.Claude, rel)
	update(t, c, db)
	if s := session(t, db, "claude:"+uuid1); !s.SourcePresent || s.MissingSince != "" {
		t.Errorf("restored: %+v", s)
	}
}

func TestUpdate_CodexArchiveMoveNotDeleted(t *testing.T) {
	c, db := setup(t)
	putBackup(t, c, source.Codex, codexA, codexJSONL("T1", "", true))
	putBackup(t, c, source.Codex, codexB, codexJSONL("T1", "", true))
	putSource(t, c, source.Codex, codexB)
	update(t, c, db)
	if n := count(t, db, `SELECT count(*) FROM sessions`); n != 1 {
		t.Fatalf("sessions = %d", n)
	}
	if s := session(t, db, "codex:T1"); !s.SourcePresent {
		t.Errorf("%+v", s)
	}
}

func TestUpdate_CodexAlternatePaths(t *testing.T) {
	c, db := setup(t)
	putBackup(t, c, source.Codex, codexA, codexJSONL("T1", "", true))
	for _, src := range []string{codexA + ".zst", codexB, codexB + ".zst"} {
		t.Run(src, func(t *testing.T) {
			os.RemoveAll(c.CodexRoot)
			putSource(t, c, source.Codex, src)
			update(t, c, db)
			if s := session(t, db, "codex:T1"); !s.SourcePresent {
				t.Errorf("%+v", s)
			}
		})
	}
}

func TestUpdate_CodexThreadsTitle(t *testing.T) {
	c, db := setup(t)
	putBackup(t, c, source.Codex, codexA, codexJSONL("T1", "", true))
	putBackup(t, c, source.Codex, codexB, codexJSONL("T1", "", true))
	write(t, filepath.Join(c.CodexRoot, "placeholder"), "")
	mkSQLite(t, filepath.Join(c.CodexRoot, "state_5.sqlite"),
		`CREATE TABLE threads (id TEXT, title TEXT, first_user_message TEXT, cwd TEXT, rollout_path TEXT)`,
		`INSERT INTO threads VALUES ('T1','스레드 제목','first','/Users/me/thread-cwd','`+filepath.Join(c.CodexRoot, codexB)+`')`)
	update(t, c, db)
	s := session(t, db, "codex:T1")
	if s.Title != "스레드 제목" || s.CWD != "/Users/me/thread-cwd" || s.PrimaryBackup != "codex/"+codexB {
		t.Errorf("%+v", s)
	}
}

func TestUpdate_ZstNotParsed(t *testing.T) {
	c, db := setup(t)
	putBackup(t, c, source.Codex, codexB+".zst", "\x28\xb5\x2f\xfdnot really zstd")
	r, err := db.Update(c, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	var key, perr sql.NullString
	q := `SELECT session_key, parse_error FROM files WHERE backup_path=?`
	if err := db.QueryRow(q, "codex/"+codexB+".zst").Scan(&key, &perr); err != nil {
		t.Fatal(err)
	}
	if perr.String != "zst" || key.Valid || r.Failed != 0 {
		t.Errorf("key=%v parse_error=%q report=%+v", key, perr.String, r)
	}
	// Once a .jsonl backup with the same name is indexed, the .zst joins its session.
	putBackup(t, c, source.Codex, codexA, codexJSONL("T1", "", true))
	update(t, c, db)
	if err := db.QueryRow(q, "codex/"+codexB+".zst").Scan(&key, &perr); err != nil {
		t.Fatal(err)
	}
	if key.String != "codex:T1" {
		t.Errorf("zst key = %v", key)
	}
	if s := session(t, db, "codex:T1"); s.PrimaryBackup != "codex/"+codexA {
		t.Errorf("PrimaryBackup = %q", s.PrimaryBackup)
	}
}

func TestUpdate_GzBackup(t *testing.T) {
	c, db := setup(t)
	rel := proj + "/" + uuid1 + ".jsonl"
	putBackup(t, c, source.Claude, rel+".gz", gz(claudeJSONL(uuid1, "compressed searchable words")))
	update(t, c, db)
	s := session(t, db, "claude:"+uuid1)
	if s.PrimaryBackup != "claude/"+rel+".gz" {
		t.Errorf("PrimaryBackup = %q", s.PrimaryBackup)
	}
	if n := count(t, db, `SELECT count(*) FROM fts WHERE fts MATCH '"searchable"'`); n != 1 {
		t.Errorf("search hits = %d", n)
	}
	var src string
	if err := db.QueryRow(`SELECT source_path FROM files`).Scan(&src); err != nil {
		t.Fatal(err)
	}
	if src != filepath.Join(c.ClaudeRoot, rel) {
		t.Errorf("source_path = %q", src)
	}

	// The backup engine turns the .gz into a previous generation and writes a raw backup.
	if err := os.Remove(c.BackupPath(source.Claude, rel+".gz")); err != nil {
		t.Fatal(err)
	}
	putBackup(t, c, source.Claude, rel+".gz.prev-20260101T000000-1", gz(claudeJSONL(uuid1, "compressed searchable words")))
	putBackup(t, c, source.Claude, rel, claudeJSONL(uuid1, "compressed searchable words")+claudeJSONL(uuid1, "more"))
	update(t, c, db)
	if s := session(t, db, "claude:"+uuid1); s.PrimaryBackup != "claude/"+rel {
		t.Errorf("PrimaryBackup = %q", s.PrimaryBackup)
	}
	if n := count(t, db, `SELECT count(*) FROM files`); n != 1 {
		t.Errorf("files = %d", n)
	}
	if n := count(t, db, `SELECT count(*) FROM fts WHERE backup_path=?`, "claude/"+rel+".gz"); n != 0 {
		t.Errorf("stale fts rows = %d", n)
	}
}

// A compaction pass replaces x.jsonl with a byte-identical x.jsonl.gz; the session must survive intact.
func TestUpdate_CompactedBackupKeepsSession(t *testing.T) {
	c, db := setup(t)
	rel := proj + "/" + uuid1 + ".jsonl"
	body := claudeJSONL(uuid1, "compacted session")
	putBackup(t, c, source.Claude, rel, body)
	update(t, c, db)
	key := "claude:" + uuid1
	before, err := db.Session(key)
	if err != nil {
		t.Fatal(err)
	}
	wantMsgs, err := Transcript(c, before)
	if err != nil {
		t.Fatal(err)
	}

	putBackup(t, c, source.Claude, rel+".gz", gz(body))
	if err := os.Remove(c.BackupPath(source.Claude, rel)); err != nil {
		t.Fatal(err)
	}
	update(t, c, db)
	after, err := db.Session(key)
	if err != nil {
		t.Fatal(err)
	}
	if after.Key != before.Key || after.Title != before.Title || !strings.HasSuffix(after.PrimaryBackup, ".gz") {
		t.Errorf("before = %+v, after = %+v", before, after)
	}
	msgs, err := Transcript(c, after)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) == 0 || !slices.Equal(msgs, wantMsgs) {
		t.Errorf("transcript = %+v, want %+v", msgs, wantMsgs)
	}
	files, err := db.Files(key)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || !strings.HasSuffix(files[0].BackupPath, ".gz") {
		t.Errorf("files = %+v", files)
	}
}

func TestUpdate_GzSubagent(t *testing.T) {
	c, db := setup(t)
	sub := proj + "/" + uuid1 + "/subagents/agent-1.jsonl"
	putBackup(t, c, source.Claude, sub+".gz", gz(claudeJSONL(uuid1, "sub")))
	update(t, c, db)
	if s := session(t, db, "claude-sub:"+sub); s.ParentKey != "claude:"+uuid1 {
		t.Errorf("%+v", s)
	}
}

func TestUpdate_RawAndGzBoth(t *testing.T) {
	c, db := setup(t)
	rel := proj + "/" + uuid1 + ".jsonl"
	putBackup(t, c, source.Claude, rel, claudeJSONL(uuid1, "raw"))
	putBackup(t, c, source.Claude, rel+".gz", gz(claudeJSONL(uuid1, "gz")))
	update(t, c, db)
	var p string
	if err := db.QueryRow(`SELECT backup_path FROM files`).Scan(&p); err != nil {
		t.Fatal(err)
	}
	if n := count(t, db, `SELECT count(*) FROM files`); n != 1 || p != "claude/"+rel {
		t.Errorf("files = %d, %q", n, p)
	}
}

func TestUpdate_PaginatedDriftWarning(t *testing.T) {
	c, db := setup(t)
	putBackup(t, c, source.Codex, codexA, codexJSONL("T1", "paginated", false))
	putBackup(t, c, source.Codex, "sessions/2026/01/02/rollout-2026-01-02T01-00-00-T2.jsonl", codexJSONL("T2", "paginated", true))
	write(t, filepath.Join(c.CodexRoot, "placeholder"), "")
	mkSQLite(t, filepath.Join(c.CodexRoot, "thread_history_1.sqlite"),
		`CREATE TABLE thread_items (thread_id TEXT, item_id TEXT)`,
		`INSERT INTO thread_items VALUES ('T1','a'),('T1','b'),('T1','c'),('T2','d')`)
	r := update(t, c, db)
	if len(r.Warnings) != 1 || !strings.Contains(r.Warnings[0], "T1") {
		t.Errorf("Warnings = %q", r.Warnings)
	}
}

func TestUpdate_DriftCheckFailureIsAWarning(t *testing.T) {
	c, db := setup(t)
	putBackup(t, c, source.Codex, codexA, codexJSONL("T1", "paginated", false))
	write(t, filepath.Join(c.CodexRoot, "placeholder"), "")
	mkSQLite(t, filepath.Join(c.CodexRoot, "thread_history_1.sqlite"), `CREATE TABLE other (x)`)
	r := update(t, c, db)
	if len(r.Warnings) != 1 || !strings.Contains(r.Warnings[0], "codex drift check failed") {
		t.Errorf("Warnings = %q", r.Warnings)
	}
}

func TestUpdate_DriftCheckWithoutHistoryDB(t *testing.T) {
	c, db := setup(t)
	putBackup(t, c, source.Codex, codexA, codexJSONL("T1", "paginated", false))
	write(t, filepath.Join(c.CodexRoot, "placeholder"), "") // root exists, thread_history_N.sqlite does not
	r := update(t, c, db)
	if len(r.Warnings) != 1 || !strings.Contains(r.Warnings[0], "codex drift check failed") {
		t.Errorf("Warnings = %q", r.Warnings)
	}
}

func TestUpdate_WalkErrorDeletesNothing(t *testing.T) {
	c, db := setup(t)
	a := "-Users-me-a/" + uuid1 + ".jsonl"
	b := "-Users-me-b/" + uuid2 + ".jsonl"
	putBackup(t, c, source.Claude, a, claudeJSONL(uuid1, "a"))
	putBackup(t, c, source.Claude, b, claudeJSONL(uuid2, "b"))
	update(t, c, db)
	if err := os.Remove(c.BackupPath(source.Claude, a)); err != nil {
		t.Fatal(err)
	}
	locked := filepath.Dir(c.BackupPath(source.Claude, b))
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o755) })
	update(t, c, db)
	if n := count(t, db, `SELECT count(*) FROM files`); n != 2 {
		t.Errorf("files = %d, want 2", n)
	}
	if n := count(t, db, `SELECT count(*) FROM sessions`); n != 2 {
		t.Errorf("sessions = %d, want 2", n)
	}
	os.Chmod(locked, 0o755)
	update(t, c, db)
	if n := count(t, db, `SELECT count(*) FROM sessions`); n != 1 {
		t.Errorf("after clean walk sessions = %d, want 1", n)
	}
}

func TestReset_ThenUpdateRebuilds(t *testing.T) {
	c, db := setup(t)
	putBackup(t, c, source.Claude, proj+"/"+uuid1+".jsonl", claudeJSONL(uuid1, "one"))
	putBackup(t, c, source.Claude, proj+"/"+uuid1+"/subagents/agent-1.jsonl", claudeJSONL(uuid1, "sub"))
	putBackup(t, c, source.Codex, codexA, codexJSONL("T1", "", true))
	update(t, c, db)
	before := count(t, db, `SELECT count(*) FROM sessions`)
	if err := db.Reset(); err != nil {
		t.Fatal(err)
	}
	for _, tbl := range []string{"files", "sessions", "fts"} {
		if n := count(t, db, `SELECT count(*) FROM `+tbl); n != 0 {
			t.Errorf("%s after Reset = %d", tbl, n)
		}
	}
	if r := update(t, c, db); r.Parsed != 3 {
		t.Errorf("Parsed = %d", r.Parsed)
	}
	if after := count(t, db, `SELECT count(*) FROM sessions`); after != before || before != 3 {
		t.Errorf("sessions before=%d after=%d", before, after)
	}
}

func TestUpdate_ConcurrentNoDuplicateRows(t *testing.T) {
	c, db := setup(t)
	db2, err := Open(filepath.Join(c.DataDir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	const n = 200
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("%08d-1111-4111-8111-111111111111", i)
		putBackup(t, c, source.Claude, proj+"/"+id+".jsonl", claudeJSONL(id, "concurrent"))
	}
	errs := make(chan error, 2)
	start := make(chan struct{})
	for _, d := range []*DB{db, db2} {
		go func(d *DB) {
			<-start
			_, err := d.Update(c, io.Discard)
			errs <- err
		}(d)
	}
	close(start)
	for i := 0; i < 2; i++ {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	if got := count(t, db, `SELECT count(*) FROM fts`); got != 2*n {
		t.Errorf("fts rows = %d, want %d", got, 2*n)
	}
}

func TestUpdate_ReadErrorKeepsRow(t *testing.T) {
	c, db := setup(t)
	rel := proj + "/" + uuid1 + ".jsonl"
	putBackup(t, c, source.Claude, rel, claudeJSONL(uuid1, "first"))
	update(t, c, db)
	p := c.BackupPath(source.Claude, rel)
	write(t, p, claudeJSONL(uuid1, "first")+claudeJSONL(uuid1, "grown"))
	if err := os.Chmod(p, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(p, 0o644) })
	if r := update(t, c, db); r.Failed != 1 || r.Unreadable != 1 {
		t.Errorf("Failed = %d, Unreadable = %d", r.Failed, r.Unreadable)
	}
	var key sql.NullString
	var size int64
	if err := db.QueryRow(`SELECT session_key, parsed_size FROM files`).Scan(&key, &size); err != nil {
		t.Fatal(err)
	}
	if key.String != "claude:"+uuid1 || size != int64(len(claudeJSONL(uuid1, "first"))) {
		t.Errorf("files row changed: key=%v size=%d", key, size)
	}
	session(t, db, "claude:"+uuid1) // still there
	os.Chmod(p, 0o644)
	if r := update(t, c, db); r.Parsed != 1 {
		t.Errorf("retry Parsed = %d", r.Parsed)
	}
}

func TestUpdate_StatErrorKeepsSourcePresent(t *testing.T) {
	c, db := setup(t)
	rel := proj + "/" + uuid1 + ".jsonl"
	putBackup(t, c, source.Claude, rel, claudeJSONL(uuid1, "hello"))
	putSource(t, c, source.Claude, rel)
	update(t, c, db)
	dir := filepath.Join(c.ClaudeRoot, proj)
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o755) })
	update(t, c, db)
	if s := session(t, db, "claude:"+uuid1); !s.SourcePresent || s.MissingSince != "" {
		t.Errorf("%+v", s)
	}
}

func TestUpdate_ParseErrorFileNotPrimary(t *testing.T) {
	c, db := setup(t)
	putBackup(t, c, source.Codex, codexA, codexJSONL("T1", "", true))
	// Readable as JSONL and with more messages, but marked parse_error='zst': must never be primary.
	putBackup(t, c, source.Codex, codexB+".zst", codexJSONL("T1", "", true)+codexJSONL("T1", "", true)[strings.Index(codexJSONL("T1", "", true), "\n")+1:])
	update(t, c, db)
	if s := session(t, db, "codex:T1"); s.PrimaryBackup != "codex/"+codexA {
		t.Errorf("PrimaryBackup = %q", s.PrimaryBackup)
	}
}

func TestUpdate_UnchangedSiblingStillCounts(t *testing.T) {
	c, db := setup(t)
	item := `{"timestamp":"2026-01-02T01:00:02Z","type":"response_item","payload":{"type":"message","role":"assistant","content":[{"type":"output_text","text":"reply"}]}}` + "\n"
	putBackup(t, c, source.Codex, codexA, codexJSONL("T1", "", true))
	putBackup(t, c, source.Codex, codexB, codexJSONL("T1", "", true)+item+item)
	update(t, c, db)
	if s := session(t, db, "codex:T1"); s.PrimaryBackup != "codex/"+codexB {
		t.Fatalf("PrimaryBackup = %q", s.PrimaryBackup)
	}
	// Only A changes; B (more messages) is not reparsed but must still be considered.
	write(t, c.BackupPath(source.Codex, codexA), codexJSONL("T1", "", true)+item)
	update(t, c, db)
	if s := session(t, db, "codex:T1"); s.PrimaryBackup != "codex/"+codexB {
		t.Errorf("PrimaryBackup = %q", s.PrimaryBackup)
	}
}

func TestUpdate_WalkErrorKeepsEmptiedSession(t *testing.T) {
	c, db := setup(t)
	a := "-Users-me-a/" + uuid1 + ".jsonl"
	b := "-Users-me-b/" + uuid2 + ".jsonl"
	putBackup(t, c, source.Claude, a, claudeJSONL(uuid1, "a"))
	putBackup(t, c, source.Claude, b, claudeJSONL(uuid2, "b"))
	update(t, c, db)
	// a's backup now has no session id, so its session has no parsed file left.
	write(t, c.BackupPath(source.Claude, a), "broken\nstill broken\n")
	locked := filepath.Dir(c.BackupPath(source.Claude, b))
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(locked, 0o755) })
	update(t, c, db)
	session(t, db, "claude:"+uuid1) // not deleted while the walk is incomplete
	os.Chmod(locked, 0o755)
	update(t, c, db)
	if n := count(t, db, `SELECT count(*) FROM sessions WHERE session_key=?`, "claude:"+uuid1); n != 0 {
		t.Errorf("session after clean walk = %d", n)
	}
}

func TestUpdate_SymlinkedBackupRoot(t *testing.T) {
	c, db := setup(t)
	rel := proj + "/" + uuid1 + ".jsonl"
	putBackup(t, c, source.Claude, rel, claudeJSONL(uuid1, "linked"))
	real := filepath.Join(t.TempDir(), "claude-backups")
	link := filepath.Join(c.DataDir, "backups", "claude")
	if err := os.Rename(link, real); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	update(t, c, db)
	if s := session(t, db, "claude:"+uuid1); s.PrimaryBackup != "claude/"+rel {
		t.Errorf("%+v", s)
	}
	// Target gone (unmounted volume): keep the rows instead of treating the harness as empty.
	if err := os.Rename(real, real+"-away"); err != nil {
		t.Fatal(err)
	}
	update(t, c, db)
	if s := session(t, db, "claude:"+uuid1); s.PrimaryBackup != "claude/"+rel {
		t.Errorf("after dangling link: %+v", s)
	}
}

// deleteFTS finds a file's rows by rowid range; the path condition keeps another file's rows that
// fall inside that range (rows interleaved by an earlier writer) from being deleted.
func TestDeleteFTS_KeepsOtherFilesInRange(t *testing.T) {
	c, db := setup(t)
	a, b := proj+"/"+uuid1+".jsonl", proj+"/"+uuid2+".jsonl"
	putBackup(t, c, source.Claude, a, claudeJSONL(uuid1, "alpha text"))
	putBackup(t, c, source.Claude, b, claudeJSONL(uuid2, "bravo text"))
	update(t, c, db)
	pa, pb := "claude/"+a, "claude/"+b
	if count(t, db, `SELECT COUNT(*) FROM fts WHERE backup_path=?`, pb) == 0 {
		t.Fatal("fixture: no fts rows for b")
	}
	// Widen a's range over every row, b's included.
	if _, err := db.Exec(`UPDATE files SET fts_lo=(SELECT MIN(rowid) FROM fts), fts_hi=(SELECT MAX(rowid) FROM fts) WHERE backup_path=?`, pa); err != nil {
		t.Fatal(err)
	}
	before := count(t, db, `SELECT COUNT(*) FROM fts WHERE backup_path=?`, pb)
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := deleteFTS(tx, pa); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM fts WHERE backup_path=?`, pa); n != 0 {
		t.Errorf("a's rows left: %d", n)
	}
	if n := count(t, db, `SELECT COUNT(*) FROM fts WHERE backup_path=?`, pb); n != before {
		t.Errorf("b's rows: %d, want %d", n, before)
	}
}

// TestReset_ForgetsDeletedText covers the README's steps to remove one session: once its backups are
// gone, a reindex must not leave its text in state.db or the WAL.
func TestReset_ForgetsDeletedText(t *testing.T) {
	c, db := setup(t)
	const canary = "canary-key-7f3a9c1e"
	rel := proj + "/" + uuid1 + ".jsonl"
	putBackup(t, c, source.Claude, rel, claudeJSONL(uuid1, "the key is "+canary))
	update(t, c, db)
	if err := os.Remove(c.BackupPath(source.Claude, rel)); err != nil {
		t.Fatal(err)
	}
	update(t, c, db) // a sync between the deletion and the reindex only deletes rows
	if err := db.Reset(); err != nil {
		t.Fatal(err)
	}
	update(t, c, db)
	for _, f := range []string{"state.db", "state.db-wal"} {
		b, err := os.ReadFile(filepath.Join(c.DataDir, f))
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		if bytes.Contains(b, []byte(canary)) {
			t.Errorf("%s still holds the deleted text", f)
		}
	}
}

func TestReset_ReaderOpenFails(t *testing.T) {
	c, db := setup(t)
	putBackup(t, c, source.Claude, proj+"/"+uuid1+".jsonl", claudeJSONL(uuid1, "one"))
	update(t, c, db)
	ro, err := OpenReadOnly(filepath.Join(c.DataDir, "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	tx, err := ro.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var n int
	if err := tx.QueryRow(`SELECT count(*) FROM sessions`).Scan(&n); err != nil { // holds a read snapshot
		t.Fatal(err)
	}
	if err := db.Reset(); err == nil || !strings.Contains(err.Error(), "close seance ui") {
		t.Errorf("Reset with a reader open: err = %v", err)
	}
}
