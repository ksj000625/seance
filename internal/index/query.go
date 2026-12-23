package index

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/ksj000625/seance/internal/parse"
	"github.com/ksj000625/seance/internal/source"
)

// ListFilter narrows List. Subagent sessions are excluded unless IncludeSub is set.
type ListFilter struct {
	Project, Harness        string
	DeletedOnly, IncludeSub bool
}

// Hit is one search result, grouped per session.
type Hit struct {
	Session SessionRow
	Snippet string
}

// ErrNotFound means no session matches.
var ErrNotFound = errors.New("session not found")

// AmbiguousError means a key prefix matches more than one session.
type AmbiguousError struct{ Candidates []SessionRow }

// Error implements error.
func (e *AmbiguousError) Error() string { return "ambiguous session prefix" }

// minPrefix is the shortest native-id prefix Resolve accepts.
const minPrefix = 8

// cols lists the sessions columns in the order scanSession reads them; prefix is a table alias with a dot.
func cols(p string) string {
	return p + `session_key, ` + p + `harness, ` + p + `native_id, ` + p + `parent_key, ` + p + `title, ` + p + `cwd, ` +
		p + `started_at, ` + p + `last_activity, ` + p + `primary_backup, ` + p + `source_present, ` + p + `source_missing_since`
}

type scanner interface{ Scan(...any) error }

func scanSession(r scanner, extra ...any) (SessionRow, error) {
	var s SessionRow
	var parent, cwd, started, last, missing sql.NullString
	dst := append([]any{&s.Key, &s.Harness, &s.NativeID, &parent, &s.Title, &cwd, &started, &last, &s.PrimaryBackup, &s.SourcePresent, &missing}, extra...)
	if err := r.Scan(dst...); err != nil {
		return s, err
	}
	s.ParentKey, s.CWD, s.StartedAt, s.LastActivity, s.MissingSince = parent.String, cwd.String, started.String, last.String, missing.String
	return s, nil
}

func collect(rows *sql.Rows, what string) ([]SessionRow, error) {
	defer rows.Close()
	var out []SessionRow
	for rows.Next() {
		s, err := scanSession(rows)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", what, err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	return out, nil
}

// likeEscape escapes LIKE wildcards for use with ESCAPE '\'.
func likeEscape(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// List returns sessions, most recent activity first.
func (db *DB) List(f ListFilter) ([]SessionRow, error) {
	q, args := `SELECT `+cols("")+` FROM sessions WHERE 1=1`, []any(nil)
	if !f.IncludeSub {
		q += ` AND parent_key IS NULL`
	}
	if f.Project != "" {
		q, args = q+` AND cwd = ?`, append(args, f.Project)
	}
	if f.Harness != "" {
		q, args = q+` AND harness = ?`, append(args, f.Harness)
	}
	if f.DeletedOnly {
		q += ` AND source_present = 0`
	}
	rows, err := db.Query(q+` ORDER BY last_activity DESC, session_key`, args...)
	if err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	return collect(rows, "list sessions")
}

// Search runs a full-text query. Queries shorter than three runes fall back to LIKE.
// Subagent matches count for their parent session. limit <= 0 means no limit.
func (db *DB) Search(q string, limit int) ([]Hit, error) {
	q = strings.ReplaceAll(q, "\x00", "") // NUL breaks FTS syntax and makes LIKE match everything
	n := len([]rune(q))
	if n == 0 {
		return nil, nil
	}
	if limit <= 0 {
		limit = -1
	}
	// Step 1 picks one best row per session in SQL; step 2 reads text only for those rows.
	// Rows are first reduced per raw session without any join (cheap), then lifted: ek is the
	// session a hit belongs to, the parent when it exists, else the matching session itself.
	const lift = ` FROM m JOIN sessions s ON s.session_key = m.sk
		JOIN sessions e ON e.session_key = COALESCE((SELECT session_key FROM sessions WHERE session_key = s.parent_key), s.session_key)`
	match := `"` + strings.ReplaceAll(q, `"`, `""`) + `"`
	var rows *sql.Rows
	var err error
	if n >= 3 {
		// bm25 cannot run inside an aggregate, so rank rows in r first, then take min() per session;
		// SQLite's bare-column rule makes rid follow the row that holds the minimum.
		rows, err = db.Query(`WITH r AS MATERIALIZED (SELECT rowid rid, session_key sk, bm25(fts) b FROM fts WHERE fts MATCH ?),
			m AS (SELECT rid, sk, min(b) b FROM r GROUP BY sk)
			SELECT m.rid, e.session_key ek, min(m.b)`+lift+
			` GROUP BY ek ORDER BY min(m.b), e.last_activity DESC, ek LIMIT ?`, match, limit)
	} else {
		rows, err = db.Query(`WITH m AS (SELECT rowid rid, session_key sk FROM fts WHERE text LIKE '%'||?||'%' ESCAPE '\' GROUP BY session_key)
			SELECT m.rid, e.session_key ek, 0`+lift+
			` GROUP BY ek ORDER BY e.last_activity DESC, ek LIMIT ?`, likeEscape(q), limit)
	}
	if err != nil {
		return nil, fmt.Errorf("search %q: %w", q, err)
	}
	type pick struct {
		rid int64
		ek  string
	}
	var picks []pick
	for rows.Next() {
		var p pick
		var rank float64
		if err := rows.Scan(&p.rid, &p.ek, &rank); err != nil {
			rows.Close()
			return nil, fmt.Errorf("search %q: %w", q, err)
		}
		picks = append(picks, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("search %q: %w", q, err)
	}
	if len(picks) == 0 {
		return nil, nil
	}
	ids, args := make([]string, len(picks)), make([]any, 0, len(picks)+1)
	if n >= 3 {
		args = append(args, match)
	}
	for i, p := range picks {
		ids[i] = "?"
		args = append(args, p.rid)
	}
	in := ` rowid IN (` + strings.Join(ids, ",") + `)`
	expr, where := `text`, ` WHERE`+in
	if n >= 3 {
		expr, where = `snippet(fts, 0, '[', ']', '…', 12)`, ` WHERE fts MATCH ? AND`+in
	}
	srows, err := db.Query(`SELECT rowid, `+expr+` FROM fts`+where, args...)
	if err != nil {
		return nil, fmt.Errorf("search %q: %w", q, err)
	}
	defer srows.Close()
	snips := map[int64]string{}
	for srows.Next() {
		var id int64
		var text string
		if err := srows.Scan(&id, &text); err != nil {
			return nil, fmt.Errorf("search %q: %w", q, err)
		}
		if n < 3 {
			text = cut(text, q)
		}
		snips[id] = text
	}
	if err := srows.Err(); err != nil {
		return nil, fmt.Errorf("search %q: %w", q, err)
	}
	hits := make([]Hit, 0, len(picks))
	for _, p := range picks {
		s, err := db.Session(p.ek)
		if err != nil {
			return nil, fmt.Errorf("search %q: %w", q, err)
		}
		hits = append(hits, Hit{s, snips[p.rid]})
	}
	return hits, nil
}

// cut returns up to 30 runes on each side of the first (case-insensitive) occurrence of q in text.
func cut(text, q string) string {
	tr, lr, qr := []rune(text), []rune(strings.ToLower(text)), []rune(strings.ToLower(q))
	if len(lr) != len(tr) { // case folding changed the length; positions would be off
		lr = tr
	}
	at := 0
	for i := 0; i+len(qr) <= len(lr); i++ {
		if string(lr[i:i+len(qr)]) == string(qr) {
			at = i
			break
		}
	}
	lo, hi := max(at-30, 0), min(at+len(qr)+30, len(tr))
	out := string(tr[lo:at]) + "[" + string(tr[at:min(at+len(qr), len(tr))]) + "]" + string(tr[min(at+len(qr), len(tr)):hi])
	if lo > 0 {
		out = "…" + out
	}
	if hi < len(tr) {
		out += "…"
	}
	return strings.Join(strings.Fields(out), " ")
}

// Resolve finds a session by native-id prefix (at least 8 characters). Subagents are included.
func (db *DB) Resolve(prefix string) (SessionRow, error) {
	if len([]rune(prefix)) < minPrefix {
		return SessionRow{}, fmt.Errorf("session id prefix must be at least %d characters", minPrefix)
	}
	rows, err := db.Query(`SELECT `+cols("")+` FROM sessions WHERE native_id LIKE ? ESCAPE '\' ORDER BY last_activity DESC, session_key`,
		likeEscape(prefix)+"%")
	if err != nil {
		return SessionRow{}, fmt.Errorf("resolve %q: %w", prefix, err)
	}
	ss, err := collect(rows, "resolve "+prefix)
	switch {
	case err != nil:
		return SessionRow{}, err
	case len(ss) == 0:
		return SessionRow{}, ErrNotFound
	case len(ss) > 1:
		for _, c := range ss { // an exact native id wins over longer ids that share it as a prefix
			if c.NativeID == prefix {
				return c, nil
			}
		}
		return SessionRow{}, &AmbiguousError{ss}
	}
	return ss[0], nil
}

// Session returns the session with the given key.
func (db *DB) Session(key string) (SessionRow, error) {
	s, err := scanSession(db.QueryRow(`SELECT `+cols("")+` FROM sessions WHERE session_key = ?`, key))
	if errors.Is(err, sql.ErrNoRows) {
		return SessionRow{}, ErrNotFound
	}
	if err != nil {
		return SessionRow{}, fmt.Errorf("session %s: %w", key, err)
	}
	return s, nil
}

// Children returns the subagent sessions of key.
func (db *DB) Children(key string) ([]SessionRow, error) {
	rows, err := db.Query(`SELECT `+cols("")+` FROM sessions WHERE parent_key = ? ORDER BY started_at, session_key`, key)
	if err != nil {
		return nil, fmt.Errorf("children of %s: %w", key, err)
	}
	return collect(rows, "children of "+key)
}

// Files returns the backup files that belong to key.
func (db *DB) Files(key string) ([]FileRow, error) {
	rows, err := db.Query(`SELECT backup_path, source_path FROM files WHERE session_key = ? ORDER BY backup_path`, key)
	if err != nil {
		return nil, fmt.Errorf("files of %s: %w", key, err)
	}
	defer rows.Close()
	var out []FileRow
	for rows.Next() {
		var f FileRow
		if err := rows.Scan(&f.BackupPath, &f.SourcePath); err != nil {
			return nil, fmt.Errorf("files of %s: %w", key, err)
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// Transcript reparses the session's primary backup and returns its messages in order.
func Transcript(c source.Config, s SessionRow) ([]parse.Message, error) {
	r, err := source.OpenBackup(filepath.Join(c.DataDir, "backups", filepath.FromSlash(s.PrimaryBackup)))
	if err != nil {
		return nil, err
	}
	defer r.Close()
	parser := parse.Claude
	if s.Harness == string(source.Codex) {
		parser = parse.Codex
	}
	ps, err := parser(r)
	if err != nil {
		return nil, err
	}
	return ps.Messages, nil
}

// WriteTranscript writes "[role] time\ntext\n" per message of Transcript.
func WriteTranscript(c source.Config, s SessionRow, w io.Writer) error {
	ms, err := Transcript(c, s)
	if err != nil {
		return err
	}
	for _, m := range ms {
		if _, err := fmt.Fprintf(w, "[%s] %s\n%s\n", m.Role, m.Time, m.Text); err != nil {
			return err
		}
	}
	return nil
}
