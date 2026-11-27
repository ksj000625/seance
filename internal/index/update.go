package index

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ksj000625/seance/internal/parse"
	"github.com/ksj000625/seance/internal/source"
)

// UpdateReport summarizes one Update.
type UpdateReport struct {
	Parsed, Failed int
	Warnings       []string
}

// backupFile is one current backup found by the walk.
type backupFile struct {
	path    string // relative to backups/, "/"-separated: "<harness>/<rel>"
	abs     string
	harness source.Harness
	srel    string // source.SourceRel of the path below backups/<harness>/
	size    int64
}

// Update reparses backup files whose size changed and refreshes sessions and source_present.
// A failure on one file is logged and counted; only database errors are returned.
func (db *DB) Update(c source.Config, log io.Writer) (UpdateReport, error) {
	var r UpdateReport
	files, walkFailed := walkBackups(c, log)

	type prev struct {
		size int64
		key  string
	}
	old := map[string]prev{}
	rows, err := db.Query(`SELECT backup_path, parsed_size, session_key FROM files`)
	if err != nil {
		return r, fmt.Errorf("read files: %w", err)
	}
	for rows.Next() {
		var p string
		var v prev
		var key sql.NullString
		if err := rows.Scan(&p, &v.size, &key); err != nil {
			rows.Close()
			return r, fmt.Errorf("read files: %w", err)
		}
		v.key = key.String
		old[p] = v
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return r, fmt.Errorf("read files: %w", err)
	}

	changed := map[string]bool{}         // session keys to recompute
	parsed := map[string]parse.Session{} // backup path -> parse result of this run
	seen := map[string]bool{}
	var zst []backupFile
	for _, f := range files {
		seen[f.path] = true
		isZst := strings.HasSuffix(f.srel, ".zst")
		if isZst {
			zst = append(zst, f)
		}
		o, known := old[f.path]
		if known && o.size == f.size {
			continue
		}
		changed[o.key] = true
		var s parse.Session
		var key, perr string
		if isZst {
			perr = "zst" // shortcut: .zst is not parsed, decompress it once compressed rollouts show up (design §8)
		} else if s, perr = parseBackup(f.abs, f.harness); perr != "" {
			r.Failed++
			fmt.Fprintf(log, "index: %s: %s\n", f.path, perr)
		} else {
			r.Parsed++
			key, _, _ = sessionKey(f.harness, f.srel, s)
			parsed[f.path] = s
			changed[key] = true
		}
		if err := db.storeFile(c, f, known, key, perr, s.Messages); err != nil {
			return r, err
		}
	}

	if !walkFailed {
		for p, o := range old {
			if seen[p] {
				continue
			}
			if err := db.deleteFile(p); err != nil {
				return r, err
			}
			changed[o.key] = true
		}
	}
	if err := db.linkZst(zst, changed); err != nil {
		return r, err
	}

	threads, _ := parse.CodexThreads(c.Root(source.Codex)) // never fails; an unreadable DB yields an empty map
	delete(changed, "")
	for key := range changed {
		if err := db.refreshSession(c, key, parsed, threads, !walkFailed, log); err != nil {
			return r, err
		}
	}
	if err := db.refreshSourcePresent(c); err != nil {
		return r, err
	}
	r.Warnings, err = db.Warnings(c)
	return r, err
}

// walkBackups lists the current backups. It reports whether any part of the walk failed,
// in which case the caller must not treat unseen files as gone.
func walkBackups(c source.Config, log io.Writer) ([]backupFile, bool) {
	var out []backupFile
	failed := false
	for _, h := range []source.Harness{source.Claude, source.Codex} {
		root := filepath.Join(c.DataDir, "backups", string(h))
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				if path == root && errors.Is(err, fs.ErrNotExist) {
					return nil // harness never backed up
				}
				failed = true
				fmt.Fprintf(log, "index: walk %s: %v\n", path, err)
				if d != nil && d.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			name := d.Name()
			if !d.Type().IsRegular() || source.IsBackupArtifact(name) || name == ".lock" {
				return nil
			}
			// x is the current backup when both x and x.gz exist.
			if strings.HasSuffix(name, ".gz") {
				if _, err := os.Stat(strings.TrimSuffix(path, ".gz")); err == nil {
					return nil
				}
			}
			fi, err := d.Info()
			if err != nil {
				failed = true
				fmt.Fprintf(log, "index: stat %s: %v\n", path, err)
				return nil
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			out = append(out, backupFile{path: string(h) + "/" + rel, abs: path, harness: h, srel: source.SourceRel(rel), size: fi.Size()})
			return nil
		})
		if err != nil {
			failed = true
			fmt.Fprintf(log, "index: walk %s: %v\n", root, err)
		}
	}
	return out, failed
}

// parseBackup parses one backup. perr is the files.parse_error value, empty on success.
func parseBackup(abs string, h source.Harness) (s parse.Session, perr string) {
	rc, err := source.OpenBackup(abs)
	if err != nil {
		return s, err.Error()
	}
	defer rc.Close()
	if h == source.Claude {
		s, err = parse.Claude(rc)
	} else {
		s, err = parse.Codex(rc)
	}
	if err != nil {
		return s, err.Error()
	}
	if s.NativeID == "" {
		return s, "no session id"
	}
	return s, ""
}

// sessionKey derives the session key, parent key, and native id from a backup's source-relative path.
func sessionKey(h source.Harness, srel string, s parse.Session) (key, parent, native string) {
	if h == source.Codex {
		if s.ParentID != "" {
			parent = "codex:" + s.ParentID
		}
		return "codex:" + s.NativeID, parent, s.NativeID
	}
	stem := strings.TrimSuffix(filepath.Base(srel), ".jsonl")
	// Anything under <proj>/<uuid>/subagents/, including workflow folders below it.
	if p := strings.Split(srel, "/"); len(p) >= 4 && p[2] == "subagents" {
		// A subagent's sessionId is its parent's; the file stem keeps native ids unique.
		return "claude-sub:" + srel, "claude:" + p[1], stem
	}
	return "claude:" + stem, "", stem
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// storeFile replaces one backup's search rows and files row in a single transaction.
func (db *DB) storeFile(c source.Config, f backupFile, known bool, key, perr string, msgs []parse.Message) error {
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("store %s: %w", f.path, err)
	}
	defer tx.Rollback() // no-op after Commit
	if known {
		if _, err := tx.Exec(`DELETE FROM fts WHERE backup_path=?`, f.path); err != nil {
			return fmt.Errorf("store %s: %w", f.path, err)
		}
	}
	if key != "" {
		ins, err := tx.Prepare(`INSERT INTO fts(text, session_key, role, backup_path) VALUES (?, ?, ?, ?)`)
		if err != nil {
			return fmt.Errorf("store %s: %w", f.path, err)
		}
		defer ins.Close()
		for _, m := range msgs {
			if _, err := ins.Exec(m.Text, key, m.Role, f.path); err != nil {
				return fmt.Errorf("store %s: %w", f.path, err)
			}
		}
	}
	src := filepath.Join(c.Root(f.harness), filepath.FromSlash(f.srel))
	if _, err := tx.Exec(`INSERT INTO files(backup_path, harness, source_path, session_key, parsed_size, parse_error)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(backup_path) DO UPDATE SET harness=excluded.harness, source_path=excluded.source_path,
		session_key=excluded.session_key, parsed_size=excluded.parsed_size, parse_error=excluded.parse_error`,
		f.path, string(f.harness), src, nullable(key), f.size, nullable(perr)); err != nil {
		return fmt.Errorf("store %s: %w", f.path, err)
	}
	return tx.Commit()
}

func (db *DB) deleteFile(path string) error {
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("delete %s: %w", path, err)
	}
	defer tx.Rollback() // no-op after Commit
	for _, q := range []string{`DELETE FROM fts WHERE backup_path=?`, `DELETE FROM files WHERE backup_path=?`} {
		if _, err := tx.Exec(q, path); err != nil {
			return fmt.Errorf("delete %s: %w", path, err)
		}
	}
	return tx.Commit()
}

// linkZst gives each .zst backup the session key of the parsed .jsonl backup with the same file name.
func (db *DB) linkZst(zst []backupFile, changed map[string]bool) error {
	if len(zst) == 0 {
		return nil
	}
	byName := map[string]string{}
	rows, err := db.Query(`SELECT source_path, session_key FROM files
		WHERE harness='codex' AND session_key IS NOT NULL AND parse_error IS NULL`)
	if err != nil {
		return fmt.Errorf("link zst: %w", err)
	}
	for rows.Next() {
		var src, key string
		if err := rows.Scan(&src, &key); err != nil {
			rows.Close()
			return fmt.Errorf("link zst: %w", err)
		}
		byName[filepath.Base(src)] = key
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("link zst: %w", err)
	}
	for _, f := range zst {
		key := byName[strings.TrimSuffix(filepath.Base(f.srel), ".zst")]
		var cur sql.NullString
		if err := db.QueryRow(`SELECT session_key FROM files WHERE backup_path=?`, f.path).Scan(&cur); err != nil {
			return fmt.Errorf("link zst %s: %w", f.path, err)
		}
		if cur.String == key {
			continue
		}
		if _, err := db.Exec(`UPDATE files SET session_key=? WHERE backup_path=?`, nullable(key), f.path); err != nil {
			return fmt.Errorf("link zst %s: %w", f.path, err)
		}
		changed[cur.String], changed[key] = true, true
	}
	return nil
}

// refreshSession recomputes one sessions row from all parsed files of key.
func (db *DB) refreshSession(c source.Config, key string, parsed map[string]parse.Session, threads map[string]parse.Thread, mayDelete bool, log io.Writer) error {
	type cand struct {
		path, src string
		harness   source.Harness
		size      int64
		s         parse.Session
	}
	rows, err := db.Query(`SELECT backup_path, harness, source_path, parsed_size FROM files
		WHERE session_key=? AND parse_error IS NULL ORDER BY backup_path`, key)
	if err != nil {
		return fmt.Errorf("refresh %s: %w", key, err)
	}
	var cands []cand
	for rows.Next() {
		var c cand
		if err := rows.Scan(&c.path, &c.harness, &c.src, &c.size); err != nil {
			rows.Close()
			return fmt.Errorf("refresh %s: %w", key, err)
		}
		cands = append(cands, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("refresh %s: %w", key, err)
	}
	if len(cands) == 0 {
		if !mayDelete {
			return nil
		}
		if _, err := db.Exec(`DELETE FROM sessions WHERE session_key=?`, key); err != nil {
			return fmt.Errorf("delete session %s: %w", key, err)
		}
		return nil
	}

	// Files of key not reparsed this run (e.g. the other copy of an archived rollout) are read again.
	usable := cands[:0]
	for _, cd := range cands {
		s, ok := parsed[cd.path]
		if !ok {
			var perr string
			if s, perr = parseBackup(filepath.Join(c.DataDir, "backups", filepath.FromSlash(cd.path)), cd.harness); perr != "" {
				fmt.Fprintf(log, "index: %s: %s\n", cd.path, perr)
				continue
			}
		}
		cd.s = s
		usable = append(usable, cd)
	}
	if len(usable) == 0 {
		return nil // unreadable right now; keep the existing row
	}

	h := usable[0].harness
	var th parse.Thread
	var hasThread bool
	if h == source.Codex {
		th, hasThread = threads[usable[0].s.NativeID]
	}
	best := -1
	for i, cd := range usable {
		if hasThread && th.RolloutPath != "" && cd.src == th.RolloutPath {
			best = i
			break
		}
	}
	if best < 0 {
		best = 0
		for i, cd := range usable {
			b := usable[best]
			if len(cd.s.Messages) > len(b.s.Messages) || len(cd.s.Messages) == len(b.s.Messages) && cd.size > b.size {
				best = i
			}
		}
	}
	p := usable[best]
	_, parent, native := sessionKey(h, source.SourceRel(strings.TrimPrefix(p.path, string(h)+"/")), p.s)
	title, cwd := p.s.Title, p.s.CWD
	if hasThread {
		switch {
		case th.Title != "":
			title = th.Title
		case parse.Title(th.FirstUserMessage) != "":
			title = parse.Title(th.FirstUserMessage)
		}
		if th.CWD != "" {
			cwd = th.CWD
		}
	}
	started, last, items := "", "", 0
	for _, cd := range usable {
		if cd.s.StartedAt != "" && (started == "" || cd.s.StartedAt < started) {
			started = cd.s.StartedAt
		}
		if cd.s.LastActivity > last {
			last = cd.s.LastActivity
		}
		items += cd.s.ResponseItems
	}
	// source_present starts at 1 so refreshSourcePresent records the moment a new session is found missing.
	_, err = db.Exec(`INSERT INTO sessions(session_key, harness, native_id, parent_key, title, cwd, started_at, last_activity,
		primary_backup, source_present, source_missing_since, history_mode, response_items)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 1, NULL, ?, ?)
		ON CONFLICT(session_key) DO UPDATE SET harness=excluded.harness, native_id=excluded.native_id,
		parent_key=excluded.parent_key, title=excluded.title, cwd=excluded.cwd, started_at=excluded.started_at,
		last_activity=excluded.last_activity, primary_backup=excluded.primary_backup,
		history_mode=excluded.history_mode, response_items=excluded.response_items`,
		key, string(h), native, nullable(parent), title, nullable(cwd), nullable(started), nullable(last),
		p.path, nullable(p.s.HistoryMode), items)
	if err != nil {
		return fmt.Errorf("upsert session %s: %w", key, err)
	}
	return nil
}

// sourceCandidates lists the paths where a backup's source may live now. Codex compresses
// rollouts (.jsonl -> .jsonl.zst) and archives them (sessions/... -> archived_sessions/<name>).
// Unarchiving needs no candidate: the next sync backs up the file at its new path.
func sourceCandidates(c source.Config, h source.Harness, p string) []string {
	if h != source.Codex {
		return []string{p}
	}
	alt := strings.TrimSuffix(p, ".zst")
	if alt == p {
		alt = p + ".zst"
	}
	archived := filepath.Join(c.Root(source.Codex), "archived_sessions")
	return []string{p, alt, filepath.Join(archived, filepath.Base(p)), filepath.Join(archived, filepath.Base(alt))}
}

// refreshSourcePresent recomputes source_present for every session and stamps source_missing_since on 1 -> 0.
func (db *DB) refreshSourcePresent(c source.Config) error {
	rows, err := db.Query(`SELECT s.session_key, s.source_present, f.harness, f.source_path
		FROM sessions s JOIN files f ON f.session_key = s.session_key`)
	if err != nil {
		return fmt.Errorf("read source paths: %w", err)
	}
	was, now := map[string]bool{}, map[string]bool{}
	for rows.Next() {
		var key, h, src string
		var present bool
		if err := rows.Scan(&key, &present, &h, &src); err != nil {
			rows.Close()
			return fmt.Errorf("read source paths: %w", err)
		}
		was[key] = present
		if now[key] {
			continue
		}
		now[key] = false
		for _, p := range sourceCandidates(c, source.Harness(h), src) {
			if _, err := os.Stat(p); err == nil {
				now[key] = true
				break
			}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read source paths: %w", err)
	}
	stamp := time.Now().UTC().Format(time.RFC3339)
	for key, present := range now {
		if present == was[key] {
			continue
		}
		var since any
		if !present {
			since = stamp
		}
		if _, err := db.Exec(`UPDATE sessions SET source_present=?, source_missing_since=? WHERE session_key=?`, present, since, key); err != nil {
			return fmt.Errorf("update source_present %s: %w", key, err)
		}
	}
	return nil
}

// Warnings computes warnings such as suspected Codex source-of-truth drift. Shared by Update and doctor.
func (db *DB) Warnings(c source.Config) ([]string, error) {
	rows, err := db.Query(`SELECT native_id FROM sessions
		WHERE harness='codex' AND history_mode='paginated' AND response_items=0 ORDER BY native_id`)
	if err != nil {
		return nil, fmt.Errorf("read sessions for warnings: %w", err)
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, fmt.Errorf("read sessions for warnings: %w", err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read sessions for warnings: %w", err)
	}
	if len(ids) == 0 {
		return nil, nil
	}
	items, err := parse.CodexHistoryItems(c.Root(source.Codex))
	if err != nil {
		return nil, err
	}
	var out []string
	for _, id := range ids {
		if items[id] > 0 {
			out = append(out, "codex source-of-truth drift suspected: "+id)
		}
	}
	return out, nil
}
