package parse

import (
	"database/sql"
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"

	_ "modernc.org/sqlite"
)

// Thread is a row of the threads table in Codex state_N.sqlite. Opened read-only (?mode=ro) only.
type Thread struct {
	ID, Title, FirstUserMessage, CWD, RolloutPath string
}

// CodexThreads reads the threads table from the highest-numbered state_N.sqlite. A missing DB yields an empty map
// and no error; an unreadable one (open, query, or schema failure) yields an empty map and the error.
func CodexThreads(codexRoot string) (map[string]Thread, error) {
	out := map[string]Thread{}
	err := withCodexDB(codexRoot, "state", func(db *sql.DB) error {
		rows, err := db.Query(`SELECT id, title, first_user_message, cwd, rollout_path FROM threads`)
		if err != nil {
			return err
		}
		defer rows.Close()
		got := map[string]Thread{}
		for rows.Next() {
			var id string
			var title, first, cwd, path sql.NullString
			if err := rows.Scan(&id, &title, &first, &cwd, &path); err != nil {
				return err
			}
			got[id] = Thread{ID: id, Title: title.String, FirstUserMessage: first.String, CWD: cwd.String, RolloutPath: path.String}
		}
		if rows.Err() == nil {
			out = got
		}
		return rows.Err()
	})
	return out, err
}

// CodexHistoryItems counts thread_items per thread in thread_history_N.sqlite, for source-of-truth drift detection.
func CodexHistoryItems(codexRoot string) (map[string]int, error) {
	out := map[string]int{}
	err := withCodexDB(codexRoot, "thread_history", func(db *sql.DB) error {
		rows, err := db.Query(`SELECT thread_id, COUNT(*) FROM thread_items GROUP BY thread_id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		got := map[string]int{}
		for rows.Next() {
			var id sql.NullString
			var n int
			if err := rows.Scan(&id, &n); err != nil {
				return err
			}
			got[id.String] = n
		}
		if rows.Err() == nil {
			out = got
		}
		return rows.Err()
	})
	return out, err
}

// withCodexDB opens <prefix>_N.sqlite with the largest N read-only and runs fn.
// A missing root or DB is not an error; any other failure is returned so callers can report it.
func withCodexDB(root, prefix string, fn func(*sql.DB) error) error {
	// ReadDir, not Glob: root may contain glob metacharacters.
	entries, err := os.ReadDir(root)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	re := regexp.MustCompile(`^` + prefix + `_(\d+)\.sqlite$`)
	best, bestN := "", -1
	for _, e := range entries {
		if m := re.FindStringSubmatch(e.Name()); m != nil {
			if n, _ := strconv.Atoi(m[1]); n > bestN {
				best, bestN = filepath.Join(root, e.Name()), n
			}
		}
	}
	if best == "" {
		return nil
	}
	// Escape the path so ?, # and % in it cannot truncate it or drop mode=ro.
	dsn := (&url.URL{Scheme: "file", Path: best, RawQuery: "mode=ro"}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return err
	}
	defer db.Close()
	return fn(db)
}
