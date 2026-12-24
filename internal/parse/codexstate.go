package parse

import (
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"time"

	_ "modernc.org/sqlite"
)

// ErrNoCodexDB means the Codex root has no <prefix>_N.sqlite. CodexThreads treats it as "no threads";
// CodexHistoryItems returns it, because drift cannot be checked without that DB (#40).
var ErrNoCodexDB = errors.New("no codex database")

// Thread is a row of the threads table in Codex state_N.sqlite. Read from a temp copy only (#48).
type Thread struct {
	ID, Title, FirstUserMessage, CWD, RolloutPath string
}

// CodexThreads reads the threads table from the highest-numbered state_N.sqlite. A missing DB yields an empty map
// and no error; an unreadable one (copy, open, query, or schema failure) yields an empty map and the error.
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
	if errors.Is(err, ErrNoCodexDB) {
		err = nil
	}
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

// withCodexDB copies <prefix>_N.sqlite with the largest N, and its sidecars, to a temp dir and runs fn on
// the copy. Opening the original, even with mode=ro, writes SQLite's -wal/-shm files under the Codex root (#48).
// A missing root or DB returns ErrNoCodexDB; any other failure is returned as is.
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
		return ErrNoCodexDB
	}
	tmp, err := os.MkdirTemp("", "seance-codexdb-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	cp := filepath.Join(tmp, filepath.Base(best))
	if err := copyDB(best, cp); err != nil {
		return err
	}
	// Escape the path so ?, # and % in it cannot truncate it.
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: cp}).String())
	if err != nil {
		return err
	}
	defer db.Close()
	return fn(db)
}

// dbFiles are the files that make up a SQLite database: a WAL holds committed pages not yet in the main
// file, and a hot rollback journal undoes a half-written one.
var dbFiles = []string{"", "-wal", "-journal"}

// copyDB copies src and its sidecars to dst, retrying while Codex writes to them during the copy.
func copyDB(src, dst string) error {
	for try := 0; try < 3; try++ {
		before := stats(src)
		for _, s := range dbFiles {
			os.Remove(dst + s) // a sidecar copied by an earlier try must not outlive its source
			if err := copyFile(src+s, dst+s); err != nil && !(s != "" && errors.Is(err, fs.ErrNotExist)) {
				return err
			}
		}
		if slices.Equal(before, stats(src)) {
			return nil
		}
		time.Sleep(50 * time.Millisecond) // let a burst of Codex writes settle before the next try
	}
	return fmt.Errorf("%s kept changing while it was copied", src)
}

// stats returns size and mtime of each of src's files, empty for a missing one.
func stats(src string) []string {
	var out []string
	for _, s := range dbFiles {
		v := ""
		if fi, err := os.Stat(src + s); err == nil {
			v = fmt.Sprint(fi.Size(), fi.ModTime().UnixNano())
		}
		out = append(out, v)
	}
	return out
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
