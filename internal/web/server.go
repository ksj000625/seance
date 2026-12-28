// Package web is the local web UI for `seance ui`. Bound to 127.0.0.1 only; a random token is required.
package web

import (
	"bytes"
	"crypto/subtle"
	"embed"
	"errors"
	"html/template"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ksj000625/seance/internal/index"
	"github.com/ksj000625/seance/internal/restore"
	"github.com/ksj000625/seance/internal/source"
)

const cookieName = "seance_token"

//go:embed templates static
var assets embed.FS

var pages = func() map[string]*template.Template {
	funcs := template.FuncMap{"pathesc": url.PathEscape, "when": when}
	m := map[string]*template.Template{}
	for _, p := range []string{"list", "search", "session"} {
		m[p] = template.Must(template.New("layout.html").Funcs(funcs).ParseFS(assets, "templates/layout.html", "templates/nav.html", "templates/"+p+".html"))
	}
	return m
}()

type server struct {
	db    *index.DB
	c     source.Config
	token string
}

// Handler serves the UI. Requests need the token and Host must equal host.
func Handler(db *index.DB, c source.Config, token, host string) http.Handler {
	s := &server{db, c, token}
	static, err := fs.Sub(assets, "static")
	if err != nil {
		panic(err) // the embed pattern guarantees the directory
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.list)
	mux.HandleFunc("GET /search", s.search)
	mux.HandleFunc("GET /s/{key}", s.session)
	mux.HandleFunc("GET /s/{key}/raw", s.raw)
	mux.HandleFunc("POST /s/{key}/restore", s.restore)
	mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServerFS(static)))

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Content-Type-Options", "nosniff")
		// Host check first: it is what stops DNS rebinding from reaching the token check.
		if r.Host != host {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		q := r.URL.Query()
		if q.Has("t") {
			if !s.match(q.Get("t")) {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: cookieName, Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
			q.Del("t")
			u := url.URL{Path: r.URL.Path, RawPath: r.URL.RawPath, RawQuery: q.Encode()}
			loc := u.RequestURI()
			if strings.HasPrefix(loc, "//") { // "//host" would be a protocol-relative redirect off this server
				loc = "/" + strings.TrimLeft(loc, "/")
			}
			http.Redirect(w, r, loc, http.StatusFound)
			return
		}
		if ck, err := r.Cookie(cookieName); err != nil || !s.match(ck.Value) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (s *server) match(v string) bool {
	return subtle.ConstantTimeCompare([]byte(v), []byte(s.token)) == 1
}

func (s *server) render(w http.ResponseWriter, page string, data any) {
	var b bytes.Buffer
	if err := pages[page].Execute(&b, data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	b.WriteTo(w)
}

// when shows an RFC3339 timestamp as local "2006-01-02 15:04"; anything else is shown as is.
func when(ts string) string {
	t, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return ts
	}
	return t.Local().Format("2006-01-02 15:04")
}

// navData is the sidebar: the cwd tree and the deleted-only switch.
type navData struct {
	Tree       []*treeNode
	NoCWD      int
	Project    string
	HasProject bool
	Deleted    bool
	Selected   bool // a cwd is in focus, so "All projects" is not highlighted
}

// nav lists sessions for the sidebar and returns them too, so the list view can reuse them.
func (s *server) nav(deleted bool, project string, hasProject bool) (navData, []index.SessionRow, error) {
	all, err := s.db.List(index.ListFilter{DeletedOnly: deleted})
	if err != nil {
		return navData{}, nil, err
	}
	counts := map[string]int{}
	for _, x := range all {
		counts[x.CWD]++
	}
	return navData{Tree: buildTree(counts, project, deleted), NoCWD: counts[""], Project: project, HasProject: hasProject,
		Deleted: deleted, Selected: hasProject || project != ""}, all, nil
}

func (s *server) list(w http.ResponseWriter, r *http.Request) {
	deleted := r.URL.Query().Get("deleted") == "1"
	// Has, not Get: "?project=" selects sessions with no cwd.
	sel, has := r.URL.Query().Get("project"), r.URL.Query().Has("project")
	nav, all, err := s.nav(deleted, sel, has)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	sessions := all
	if has {
		sessions = nil
		for _, x := range all {
			if x.CWD == sel {
				sessions = append(sessions, x)
			}
		}
	}
	s.render(w, "list", map[string]any{"Nav": nav, "Sessions": sessions})
}

const searchLimit = 50

func (s *server) search(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query().Get("q")
	hits, err := s.db.Search(q, searchLimit)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	nav, _, err := s.nav(false, "", false)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.render(w, "search", map[string]any{"Nav": nav, "Query": q, "Hits": hits})
}

// lookup loads the session named in the path, writing 404 or 500 when it cannot.
func (s *server) lookup(w http.ResponseWriter, r *http.Request) (index.SessionRow, bool) {
	sess, err := s.db.Session(r.PathValue("key"))
	if errors.Is(err, index.ErrNotFound) {
		http.NotFound(w, r)
		return sess, false
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return sess, false
	}
	return sess, true
}

type rawFile struct {
	Name string
	path string
	prev bool
}

// rawFiles lists the session's backups followed by each one's previous generations.
// The raw view addresses them by index only, so no client input ever becomes a path.
func (s *server) rawFiles(key string) ([]rawFile, error) {
	files, err := s.db.Files(key)
	if err != nil {
		return nil, err
	}
	var out []rawFile
	for _, f := range files {
		p := filepath.Join(s.c.DataDir, "backups", filepath.FromSlash(f.BackupPath))
		out = append(out, rawFile{Name: filepath.Base(p), path: p})
		// ReadDir and a name prefix, not Glob: backup paths may contain glob metacharacters.
		dir, base := filepath.Dir(p), source.SourceRel(filepath.Base(p))
		ents, err := os.ReadDir(dir)
		if errors.Is(err, fs.ErrNotExist) { // backup gone: no generations to list, the transcript shows the error
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, e := range ents {
			if n := e.Name(); strings.HasPrefix(n, base+".prev-") || strings.HasPrefix(n, base+".gz.prev-") {
				out = append(out, rawFile{Name: n, path: filepath.Join(dir, n), prev: true})
			}
		}
	}
	return out, nil
}

func (s *server) session(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.lookup(w, r)
	if !ok {
		return
	}
	kids, err := s.db.Children(sess.Key)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	raws, err := s.rawFiles(sess.Key)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	hasPrev := false
	for _, f := range raws {
		hasPrev = hasPrev || f.prev
	}
	if !hasPrev {
		raws = nil
	}
	msgs, err := index.Transcript(s.c, sess)
	readErr := ""
	if err != nil {
		readErr = err.Error()
	}
	nav, _, err := s.nav(false, sess.CWD, false)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	resume, canRestore := restore.ShellLine(sess), restore.CanRestore(sess)
	var parent *index.SessionRow
	if sess.Harness == "claude" && sess.ParentKey != "" {
		// A Claude subagent cannot be resumed on its own; resume and restore go through its parent (#53).
		resume, canRestore = "", false
		p, err := s.db.Session(sess.ParentKey)
		if err != nil && !errors.Is(err, index.ErrNotFound) {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if err == nil {
			parent, resume = &p, restore.ShellLine(p)
			canRestore = restore.CanRestore(p) || restore.CanRestore(sess)
		}
	}
	s.render(w, "session", map[string]any{
		"Nav": nav, "S": sess, "Parent": parent, "Children": kids, "Raw": raws, "Messages": msgs, "ReadErr": readErr,
		"Resume": resume, "CanRestore": canRestore, "Token": s.token,
	})
}

func (s *server) raw(w http.ResponseWriter, r *http.Request) {
	g, err := strconv.Atoi(r.URL.Query().Get("g"))
	if err != nil {
		http.Error(w, "bad generation", http.StatusBadRequest)
		return
	}
	sess, ok := s.lookup(w, r)
	if !ok {
		return
	}
	raws, err := s.rawFiles(sess.Key)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if g < 0 || g >= len(raws) {
		http.NotFound(w, r)
		return
	}
	rc, err := source.OpenBackup(raws[g].path)
	if errors.Is(err, fs.ErrNotExist) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer rc.Close()
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	io.Copy(w, rc) // headers are sent; a mid-stream error can only cut the response short
}

func (s *server) restore(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
	if !s.match(r.PostFormValue("token")) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	key := r.PathValue("key")
	res, err := restore.Restore(s.db, s.c, key)
	// Restore works on a Claude subagent's parent session (#53), so the hint and the redirect name the parent.
	if sess, serr := s.db.Session(key); serr == nil && sess.Harness == "claude" && sess.ParentKey != "" {
		key = sess.ParentKey
	}
	switch {
	case errors.Is(err, index.ErrNotFound):
		http.NotFound(w, r)
	case errors.Is(err, restore.ErrSourcePresent):
		http.Error(w, "restore: the session file still exists; nothing was written. Resume it instead.", http.StatusConflict)
	case errors.Is(err, restore.ErrUnsupported):
		http.Error(w, "restore: "+err.Error(), http.StatusBadRequest)
	case errors.Is(err, restore.ErrNoParent):
		http.Error(w, "restore: "+err.Error(), http.StatusConflict)
	case err != nil:
		msg := "restore: " + err.Error()
		if len(res.Failed) > 0 {
			// Once the main file is back the page drops its Restore button, so the rerun goes through the CLI (#42).
			msg += "\nFix the cause and run `seance restore " + nativeID(s.db, key) + "`; files already restored are skipped."
		}
		http.Error(w, msg, http.StatusInternalServerError)
	default:
		http.Redirect(w, r, "/s/"+url.PathEscape(key), http.StatusSeeOther)
	}
}

// nativeID returns the id `seance restore` takes for key, or key itself if the lookup fails.
func nativeID(db *index.DB, key string) string {
	if sess, err := db.Session(key); err == nil {
		return sess.NativeID
	}
	return key
}
