package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ksj000625/seance/internal/index"
	"github.com/ksj000625/seance/internal/source"
)

const searchLimit = 20

// openIndex opens an existing state.db; it does not create one.
func openIndex(cmd string) (source.Config, *index.DB, bool) {
	c, err := loadConfig()
	if err != nil {
		fmt.Fprintln(os.Stderr, cmd+":", err)
		return c, nil, false
	}
	p := filepath.Join(c.DataDir, "state.db")
	if _, err := os.Stat(p); err != nil {
		fmt.Fprintln(os.Stderr, cmd+": no index found, run `seance sync` first")
		return c, nil, false
	}
	db, err := index.Open(p)
	if err != nil {
		fmt.Fprintln(os.Stderr, cmd+":", err)
		return c, nil, false
	}
	return c, db, true
}

// sessionLine formats one list row: id, harness, local date, deleted marker, title, cwd.
func sessionLine(s index.SessionRow) string {
	id := s.NativeID
	if len(id) > 8 {
		id = id[:8]
	}
	return formatSessionLine(id, s)
}

func formatSessionLine(id string, s index.SessionRow) string {
	date := ""
	if t, err := time.Parse(time.RFC3339, s.LastActivity); err == nil {
		date = t.Local().Format("2006-01-02")
	}
	del := ""
	if !s.SourcePresent {
		del = "⚠deleted"
	}
	return fmt.Sprintf("%s  %s  %-10s  %-8s  %s  %s", id, s.Harness, date, del, s.Title, s.CWD)
}

func printSessions(w io.Writer, ss []index.SessionRow) {
	for _, s := range ss {
		fmt.Fprintln(w, sessionLine(s))
	}
}

func runList(args []string) int {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	var f index.ListFilter
	fs.StringVar(&f.Project, "project", "", "only sessions started in this directory")
	fs.StringVar(&f.Harness, "harness", "", "claude or codex")
	fs.BoolVar(&f.DeletedOnly, "deleted", false, "only sessions whose source file is gone")
	fs.BoolVar(&f.IncludeSub, "subagents", false, "include subagent sessions")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	_, db, ok := openIndex("list")
	if !ok {
		return 1
	}
	defer db.Close()
	ss, err := db.List(f)
	if err != nil {
		fmt.Fprintln(os.Stderr, "list:", err)
		return 1
	}
	printSessions(os.Stdout, ss)
	return 0
}

func runSearch(args []string) int {
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: seance search <query>")
		return 2
	}
	_, db, ok := openIndex("search")
	if !ok {
		return 1
	}
	defer db.Close()
	hits, err := db.Search(args[0], searchLimit)
	if err != nil {
		fmt.Fprintln(os.Stderr, "search:", err)
		return 1
	}
	for _, h := range hits {
		fmt.Println(sessionLine(h.Session))
		fmt.Println("    " + strings.Join(strings.Fields(h.Snippet), " "))
	}
	return 0
}

// resolveKey resolves a prefix; on ambiguity it prints the candidates and reports failure.
func resolveKey(cmd string, db *index.DB, prefix string) (index.SessionRow, bool) {
	s, err := db.Resolve(prefix)
	var amb *index.AmbiguousError
	switch {
	case errors.As(err, &amb):
		fmt.Fprintln(os.Stderr, cmd+": ambiguous prefix, candidates:")
		printSessions(os.Stderr, amb.Candidates)
	case errors.Is(err, index.ErrNotFound):
		fmt.Fprintln(os.Stderr, cmd+": no session matches", prefix)
	case err != nil:
		fmt.Fprintln(os.Stderr, cmd+":", err)
	default:
		return s, true
	}
	return s, false
}

func runShow(args []string) int {
	if len(args) != 1 {
		fmt.Fprintln(os.Stderr, "usage: seance show <key>")
		return 2
	}
	c, db, ok := openIndex("show")
	if !ok {
		return 1
	}
	defer db.Close()
	s, ok := resolveKey("show", db, args[0])
	if !ok {
		return 1
	}
	if err := index.WriteTranscript(c, s, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "show:", err)
		return 1
	}
	return 0
}
